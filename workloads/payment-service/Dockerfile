# Stage 1: Build the application
FROM golang:1.27.4 AS builder

WORKDIR /app

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /payment-service ./cmd/payment-service

# Stage 2: Runtime environment
FROM alpine:3.23

WORKDIR /app

COPY --from=builder /payment-service /app/payment-service

USER 65534:65534

EXPOSE 8082

CMD ["/app/payment-service"]