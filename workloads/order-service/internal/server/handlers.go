package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/siddharth251206/ChaosPilot/workloads/order-service/internal/client"
)

const (
	maxRequestBodyBytes = 64 << 10 // 64 KiB
	maxIDLength         = 128
	maxRequestIDLength  = 64
	maxOrderQuantity    = 10_000
)

type statusResponse struct {
	Status string `json:"status"`
}

type infoResponse struct {
	Service string `json:"service"`
	Version string `json:"version"`
	Status  string `json:"status"`
}

type errorResponse struct {
	Error   string `json:"error"`
	OrderID string `json:"order_id,omitempty"`
	Message string `json:"message"`
}

type orderRequest struct {
	CustomerID  string `json:"customer_id"`
	ItemID      string `json:"item_id"`
	Quantity    int    `json:"quantity"`
	AmountCents int64  `json:"amount_cents"`
	Currency    string `json:"currency"`
}

type orderResponse struct {
	OrderID     string `json:"order_id"`
	PaymentID   string `json:"payment_id,omitempty"`
	CustomerID  string `json:"customer_id"`
	ItemID      string `json:"item_id"`
	Quantity    int    `json:"quantity"`
	AmountCents int64  `json:"amount_cents"`
	Currency    string `json:"currency"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, r, http.StatusOK, statusResponse{Status: "alive"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if !s.IsReady() {
		s.writeJSON(w, r, http.StatusServiceUnavailable, statusResponse{Status: "not_ready"})
		return
	}
	s.writeJSON(w, r, http.StatusOK, statusResponse{Status: "ready"})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, r, http.StatusOK, infoResponse{
		Service: s.serviceName,
		Version: s.version,
		Status:  "ok",
	})
}

func (s *Server) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	reqID := requestIDFromContext(r.Context())

	req, errStatus, errCode, errMsg := s.decodeAndValidateOrder(r)
	if errStatus != 0 {
		s.writeError(w, r, errStatus, errCode, "", errMsg)
		return
	}

	orderID, err := newRandomID("ord")
	if err != nil {
		s.logger.Error("failed to generate order id", "request_id", reqID, "error", err)
		s.writeError(w, r, http.StatusInternalServerError, "internal_error", "", "unable to process order request")
		return
	}

	payRes, err := s.paymentClient.ProcessPayment(r.Context(), client.PaymentRequest{
		OrderID:     orderID,
		AmountCents: req.AmountCents,
		Currency:    req.Currency,
	}, reqID)
	if err != nil {
		s.handlePaymentError(w, r, reqID, orderID, err)
		return
	}

	switch payRes.Status {
	case "approved":
		s.logger.Info("order confirmed",
			"request_id", reqID,
			"order_id", orderID,
			"payment_id", payRes.PaymentID,
			"customer_id", req.CustomerID,
			"item_id", req.ItemID,
			"quantity", req.Quantity,
			"amount_cents", req.AmountCents,
			"currency", req.Currency,
		)
		s.writeJSON(w, r, http.StatusCreated, orderResponse{
			OrderID:     orderID,
			PaymentID:   payRes.PaymentID,
			CustomerID:  req.CustomerID,
			ItemID:      req.ItemID,
			Quantity:    req.Quantity,
			AmountCents: req.AmountCents,
			Currency:    req.Currency,
			Status:      "confirmed",
		})
	case "declined":
		s.logger.Info("order payment declined",
			"request_id", reqID,
			"order_id", orderID,
			"payment_id", payRes.PaymentID,
			"amount_cents", req.AmountCents,
			"currency", req.Currency,
			"reason", payRes.Reason,
		)
		s.writeJSON(w, r, http.StatusPaymentRequired, orderResponse{
			OrderID:     orderID,
			PaymentID:   payRes.PaymentID,
			CustomerID:  req.CustomerID,
			ItemID:      req.ItemID,
			Quantity:    req.Quantity,
			AmountCents: req.AmountCents,
			Currency:    req.Currency,
			Status:      "payment_declined",
			Reason:      payRes.Reason,
		})
	default:
		s.logger.Error("unexpected payment status returned",
			"request_id", reqID,
			"order_id", orderID,
			"payment_status", payRes.Status,
		)
		s.writeError(w, r, http.StatusBadGateway, "payment_unavailable", orderID, "payment service returned an invalid status")
	}
}

func (s *Server) handlePaymentError(w http.ResponseWriter, r *http.Request, reqID, orderID string, err error) {
	switch {
	case errors.Is(err, client.ErrCallerCanceled):
		// The client has disconnected; stop processing without writing a misleading response.
		s.logger.Info("order request canceled by caller",
			"request_id", reqID,
			"order_id", orderID,
		)
		return
	case errors.Is(err, client.ErrPaymentTimeout):
		s.logger.Warn("payment request timed out; payment outcome unknown",
			"request_id", reqID,
			"order_id", orderID,
			"error", err,
		)
		s.writeError(w, r, http.StatusGatewayTimeout, "payment_outcome_unknown", orderID, "payment request timed out; payment outcome is unknown and was not retried")
	default:
		s.logger.Error("payment service request failed",
			"request_id", reqID,
			"order_id", orderID,
			"error", err,
		)
		s.writeError(w, r, http.StatusBadGateway, "payment_unavailable", orderID, "payment service is unavailable or returned an invalid response")
	}
}

func (s *Server) decodeAndValidateOrder(r *http.Request) (orderRequest, int, string, string) {
	var req orderRequest

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(&req); err != nil {
		status, code, msg := classifyJSONDecodeError(err, s.logger, requestIDFromContext(r.Context()))
		return orderRequest{}, status, code, msg
	}

	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return orderRequest{}, http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds maximum allowed size"
			}
		}
		return orderRequest{}, http.StatusBadRequest, "invalid_request", "request body must contain a single JSON object"
	}

	req.CustomerID = strings.TrimSpace(req.CustomerID)
	req.ItemID = strings.TrimSpace(req.ItemID)
	req.Currency = strings.TrimSpace(req.Currency)

	if errMsg := validateOrderRequest(req); errMsg != "" {
		return orderRequest{}, http.StatusBadRequest, "invalid_request", errMsg
	}

	return req, 0, "", ""
}

func classifyJSONDecodeError(err error, logger interface{ Debug(string, ...any) }, reqID string) (int, string, string) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds maximum allowed size"
	}
	if errors.Is(err, io.EOF) {
		return http.StatusBadRequest, "invalid_request", "request body must not be empty"
	}
	logger.Debug("rejected order request json", "request_id", reqID, "error", err)
	return http.StatusBadRequest, "invalid_request", "request body contains malformed JSON or unsupported fields"
}

func validateOrderRequest(req orderRequest) string {
	if req.CustomerID == "" {
		return "customer_id is required"
	}
	if len(req.CustomerID) > maxIDLength || hasControlChars(req.CustomerID) {
		return "customer_id is invalid"
	}
	if req.ItemID == "" {
		return "item_id is required"
	}
	if len(req.ItemID) > maxIDLength || hasControlChars(req.ItemID) {
		return "item_id is invalid"
	}
	if req.Quantity <= 0 || req.Quantity > maxOrderQuantity {
		return fmt.Sprintf("quantity must be between 1 and %d", maxOrderQuantity)
	}
	if req.AmountCents <= 0 {
		return "amount_cents must be greater than zero"
	}
	if !isValidCurrency(req.Currency) {
		return "currency must be a 3-letter uppercase code"
	}
	return ""
}

func isValidCurrency(code string) bool {
	if len(code) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if code[i] < 'A' || code[i] > 'Z' {
			return false
		}
	}
	return true
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	s.writeError(w, r, http.StatusNotFound, "not_found", "", fmt.Sprintf("route %s was not found", r.URL.Path))
}

func (s *Server) allowMethods(next http.HandlerFunc, methods ...string) http.HandlerFunc {
	allowHeader := strings.Join(methods, ", ")
	return func(w http.ResponseWriter, r *http.Request) {
		for _, m := range methods {
			if r.Method == m {
				next(w, r)
				return
			}
		}
		w.Header().Set("Allow", allowHeader)
		s.writeError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "", fmt.Sprintf("method %s is not allowed on %s", r.Method, r.URL.Path))
	}
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, status int, code, orderID, message string) {
	s.writeJSON(w, r, status, errorResponse{
		Error:   code,
		OrderID: orderID,
		Message: message,
	})
}

func (s *Server) writeJSON(w http.ResponseWriter, r *http.Request, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		s.logger.Error("failed to encode json response", "request_id", requestIDFromContext(r.Context()), "error", err)
		fallback := []byte(`{"error":"internal_error","message":"failed to encode response"}` + "\n")
		s.writePreparedJSON(w, r, http.StatusInternalServerError, fallback)
		return
	}

	body = append(body, '\n')
	s.writePreparedJSON(w, r, status, body)
}

func (s *Server) writePreparedJSON(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r != nil && r.Method == http.MethodHead {
		return
	}
	if _, err := w.Write(body); err != nil {
		s.logger.Error("failed to write http response", "request_id", requestIDFromContext(r.Context()), "error", err)
	}
}

func newRandomID(prefix string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return prefix + "-" + hex.EncodeToString(raw[:]), nil
}

func isValidRequestID(id string) bool {
	if len(id) == 0 || len(id) > maxRequestIDLength {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isAllowedPunct := c == '-' || c == '_' || c == '.'
		if !isAlphaNum && !isAllowedPunct {
			return false
		}
	}
	return true
}
