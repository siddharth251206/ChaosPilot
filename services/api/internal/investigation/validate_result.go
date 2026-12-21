package investigation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"time"
)

const valueTolerance = 1e-6

var (
	citationIDPattern = regexp.MustCompile(`^cit-[0-9a-f]{64}$`)
	unsafeTextPattern = regexp.MustCompile(`(?i)(https?://|sudo\s|rm\s+-rf|curl\s|docker\s+exec|sh\s+-c|bash\s+-c)`)

	allowedAssessmentStatuses = map[string]bool{
		"supported_hypothesis":  true,
		"inconclusive":          true,
		"insufficient_evidence": true,
	}
	allowedAffectedComponents = map[string]bool{
		"order-service":                  true,
		"payment-service":                true,
		"order-service->payment-service": true,
		"unknown":                        true,
	}
	allowedActionTypes = map[string]bool{
		"no_action_escalate":     true,
		"observe_and_verify":     true,
		"investigate_dependency": true,
		"restart_service":        true,
		"enable_circuit_breaker": true,
	}
	allowedQueryIDs = map[string]bool{
		"availability":             true,
		"request_rate":             true,
		"error_ratio_5xx":          true,
		"http_p95_latency":         true,
		"dependency_p95_latency":   true,
		"dependency_outcome_rates": true,
	}
	allowedMetricStatuses = map[string]bool{
		"valid":          true,
		"missing":        true,
		"non_finite":     true,
		"partial":        true,
		"query_error":    true,
		"invalid_domain": true,
		"ambiguous":      true,
	}
	allowedFailureReasons = map[string]bool{
		"investigator_not_configured": true,
		"evidence_not_found":          true,
		"evidence_bad_request":        true,
		"evidence_unavailable":        true,
		"evidence_validation_failed":  true,
		"insufficient_evidence":       true,
		"malformed_output":            true,
		"validation_failed":           true,
		"provider_error":              true,
		"provider_refusal":            true,
		"output_truncated":            true,
		"timeout":                     true,
		"budget_exhausted":            true,
		"canceled":                    true,
	}
)

// FrozenContextHeader captures the fields of InvestigationContextPayload needed to cross-check
// returned results and citations in Go without trusting Python's validator.
type FrozenContextHeader struct {
	SchemaVersion          string             `json:"schema_version"`
	IncidentID             string             `json:"incident_id"`
	OpeningEventID         string             `json:"opening_event_id"`
	SnapshotID             string             `json:"snapshot_id"`
	ConfiguredTopology     frozenTopology     `json:"configured_topology"`
	ObservedFacts          []frozenMetricItem `json:"observed_facts"`
	DerivedMetricSummaries []frozenMetricItem `json:"derived_metric_summaries"`
}

type frozenTopology struct {
	Services []string `json:"services"`
}

type frozenMetricItem struct {
	CitationID     string             `json:"citation_id"`
	QueryID        string             `json:"query_id"`
	Status         string             `json:"status"`
	Summary        *frozenSummary     `json:"summary"`
	BoundedSamples []frozenSampleItem `json:"bounded_samples"`
}

type frozenSummary struct {
	Min            *float64 `json:"min"`
	Max            *float64 `json:"max"`
	Mean           *float64 `json:"mean"`
	FirstValue     *float64 `json:"first_value"`
	LastValue      *float64 `json:"last_value"`
	FirstTimestamp string   `json:"first_timestamp"`
	LastTimestamp  string   `json:"last_timestamp"`
}

type frozenSampleItem struct {
	Timestamp string   `json:"timestamp"`
	Value     *float64 `json:"value"`
	Quality   string   `json:"quality"`
}

// ParseAndVerifyFrozenContext checks raw canonical UTF-8 byte digest AND parses scope metadata.
func ParseAndVerifyFrozenContext(rawCanonicalJSON []byte, expectedDigest, incidentID, openingEventID, snapshotID string) (FrozenContextHeader, error) {
	if err := VerifyFrozenContextDigest(rawCanonicalJSON, expectedDigest); err != nil {
		return FrozenContextHeader{}, err
	}
	var hdr FrozenContextHeader
	if err := json.Unmarshal(rawCanonicalJSON, &hdr); err != nil {
		return FrozenContextHeader{}, fmt.Errorf("%w: parse frozen context JSON: %v", ErrInvalid, err)
	}
	if hdr.SchemaVersion != SchemaVersionV1 {
		return FrozenContextHeader{}, fmt.Errorf("%w: frozen context schema_version %q", ErrInvalid, hdr.SchemaVersion)
	}
	if hdr.IncidentID != incidentID || hdr.OpeningEventID != openingEventID || hdr.SnapshotID != snapshotID {
		return FrozenContextHeader{}, fmt.Errorf("%w: frozen context scope mismatch", ErrInvalid)
	}
	return hdr, nil
}

// UntrustedResult mirrors contracts/investigation-result.v1.schema.json returned by Python.
type UntrustedResult struct {
	SchemaVersion         string              `json:"schema_version"`
	IncidentID            string              `json:"incident_id"`
	OpeningEventID        string              `json:"opening_event_id"`
	Status                string              `json:"status"`
	FailureReason         string              `json:"failure_reason"`
	ErrorDetail           string              `json:"error_detail"`
	SnapshotID            string              `json:"snapshot_id"`
	EvidenceContentDigest string              `json:"evidence_content_digest"`
	CoverageStatus        string              `json:"coverage_status"`
	DataSufficiency       string              `json:"data_sufficiency"`
	Attempts              untrustedAttempts   `json:"attempts"`
	Proposal              json.RawMessage     `json:"proposal"`
	UncertaintyNotes      []string            `json:"uncertainty_notes"`
	Telemetry             *untrustedTelemetry `json:"telemetry"`
}

type untrustedAttempts struct {
	EvidenceFetches         *int `json:"evidence_fetches"`
	ModelAttempts           *int `json:"model_attempts"`
	ValidationRetries       *int `json:"validation_retries"`
	ModelRequestsInitiated  *int `json:"model_requests_initiated"`
	ModelResponsesCompleted *int `json:"model_responses_completed"`
}

type untrustedTelemetry struct {
	PromptVersion     string          `json:"prompt_version"`
	ProviderName      string          `json:"provider_name"`
	ConfiguredModel   string          `json:"configured_model"`
	ModelVersion      string          `json:"model_version"`
	FinishReason      string          `json:"finish_reason"`
	DurationMS        *float64        `json:"duration_ms"`
	ProviderOutcome   string          `json:"provider_outcome"`
	ValidationOutcome string          `json:"validation_outcome"`
	Usage             *untrustedUsage `json:"usage"`
}

type untrustedUsage struct {
	PromptTokens  *int `json:"prompt_tokens"`
	OutputTokens  *int `json:"output_tokens"`
	ThoughtTokens *int `json:"thought_tokens"`
	CachedTokens  *int `json:"cached_tokens"`
	TotalTokens   *int `json:"total_tokens"`
}

type untrustedProposal struct {
	SchemaVersion         string                `json:"schema_version"`
	IncidentID            string                `json:"incident_id"`
	OpeningEventID        string                `json:"opening_event_id"`
	SnapshotID            string                `json:"snapshot_id"`
	EvidenceContentDigest string                `json:"evidence_content_digest"`
	AssessmentStatus      string                `json:"assessment_status"`
	RootCauseSummary      string                `json:"root_cause_summary"`
	AffectedComponent     string                `json:"affected_component"`
	DependencyPath        []string              `json:"dependency_path"`
	Confidence            untrustedConfidence   `json:"confidence"`
	EvidenceCitations     []untrustedCitation   `json:"evidence_citations"`
	AlternativeHypotheses []untrustedHypothesis `json:"alternative_hypotheses"`
	UncertaintyNotes      []string              `json:"uncertainty_notes"`
	RecommendedAction     untrustedAction       `json:"recommended_action"`
}

type untrustedConfidence struct {
	Score                   *float64 `json:"score"`
	IsCalibratedProbability *bool    `json:"is_calibrated_probability"`
	Rationale               string   `json:"rationale"`
}

type untrustedCitation struct {
	CitationID          string   `json:"citation_id"`
	QueryID             string   `json:"query_id"`
	ObservationSummary  string   `json:"observation_summary"`
	ReferencedStatus    string   `json:"referenced_status"`
	ReferencedValue     *float64 `json:"referenced_value"`
	ReferencedTimestamp string   `json:"referenced_timestamp"`
}

type untrustedHypothesis struct {
	Summary       string `json:"summary"`
	WhyNotPrimary string `json:"why_not_primary"`
}

type untrustedAction struct {
	ActionType      string `json:"action_type"`
	TargetComponent string `json:"target_component"`
	Rationale       string `json:"rationale"`
}

// ValidatedResult contains sanitized, Go-verified telemetry and outcome extracted from Python's response.
type ValidatedResult struct {
	Status          Status
	FailureReason   string
	ErrorDetail     string
	ModelVersion    string
	FinishReason    string
	Telemetry       Telemetry
	ProposalPayload json.RawMessage
	Uncertainty     []string
}

// ValidateFrozenResult strictly validates Python's untrusted InvestigationResult JSON against the
// frozen context and expected scope identifiers. AI outputs are never trusted blindly.
func ValidateFrozenResult(rawBody []byte, hdr FrozenContextHeader, expectedDigest string) (ValidatedResult, error) {
	var res UntrustedResult
	if err := decodeDisallowUnknown(rawBody, &res); err != nil {
		return ValidatedResult{}, fmt.Errorf("%w: invalid investigation result JSON: %v", ErrInvalid, err)
	}
	if res.SchemaVersion != SchemaVersionV1 {
		return ValidatedResult{}, fmt.Errorf("%w: unsupported result schema_version %q", ErrInvalid, res.SchemaVersion)
	}
	if res.IncidentID != hdr.IncidentID || res.OpeningEventID != hdr.OpeningEventID {
		return ValidatedResult{}, fmt.Errorf("%w: result incident/episode identity mismatch", ErrInvalid)
	}
	if res.SnapshotID != "" && res.SnapshotID != hdr.SnapshotID {
		return ValidatedResult{}, fmt.Errorf("%w: result snapshot_id mismatch", ErrInvalid)
	}
	if res.EvidenceContentDigest != "" && res.EvidenceContentDigest != expectedDigest {
		return ValidatedResult{}, fmt.Errorf("%w: result evidence_content_digest mismatch", ErrInvalid)
	}

	// Attempt count consistency checks (frozen execution must never re-fetch evidence).
	if res.Attempts.EvidenceFetches == nil || *res.Attempts.EvidenceFetches != 0 {
		return ValidatedResult{}, fmt.Errorf("%w: frozen execution must report evidence_fetches=0", ErrInvalid)
	}
	if res.Attempts.ModelAttempts == nil || *res.Attempts.ModelAttempts < 0 ||
		res.Attempts.ValidationRetries == nil || *res.Attempts.ValidationRetries < 0 {
		return ValidatedResult{}, fmt.Errorf("%w: attempt counters must be non-negative", ErrInvalid)
	}
	if res.Attempts.ModelRequestsInitiated != nil && *res.Attempts.ModelRequestsInitiated < 0 {
		return ValidatedResult{}, fmt.Errorf("%w: model_requests_initiated must be >= 0", ErrInvalid)
	}
	if res.Attempts.ModelResponsesCompleted != nil && *res.Attempts.ModelResponsesCompleted < 0 {
		return ValidatedResult{}, fmt.Errorf("%w: model_responses_completed must be >= 0", ErrInvalid)
	}
	if res.Attempts.ModelRequestsInitiated != nil && res.Attempts.ModelResponsesCompleted != nil &&
		*res.Attempts.ModelResponsesCompleted > *res.Attempts.ModelRequestsInitiated {
		return ValidatedResult{}, fmt.Errorf("%w: model_responses_completed exceeds model_requests_initiated", ErrInvalid)
	}

	tel := Telemetry{
		EvidenceFetches:         res.Attempts.EvidenceFetches,
		ModelRequestsInitiated:  res.Attempts.ModelRequestsInitiated,
		ModelResponsesCompleted: res.Attempts.ModelResponsesCompleted,
		ValidationRetries:       res.Attempts.ValidationRetries,
	}
	if tel.ModelRequestsInitiated == nil {
		tel.ModelRequestsInitiated = res.Attempts.ModelAttempts
	}
	var modelVer, finReason string
	if res.Telemetry != nil {
		modelVer = strings.TrimSpace(res.Telemetry.ModelVersion)
		finReason = strings.TrimSpace(res.Telemetry.FinishReason)
		if res.Telemetry.DurationMS != nil {
			d := *res.Telemetry.DurationMS
			if math.IsNaN(d) || math.IsInf(d, 0) || d < 0 {
				return ValidatedResult{}, fmt.Errorf("%w: invalid duration_ms", ErrInvalid)
			}
			tel.DurationMS = res.Telemetry.DurationMS
		}
		if res.Telemetry.Usage != nil {
			u := res.Telemetry.Usage
			for _, p := range []*int{u.PromptTokens, u.OutputTokens, u.ThoughtTokens, u.CachedTokens, u.TotalTokens} {
				if p != nil && *p < 0 {
					return ValidatedResult{}, fmt.Errorf("%w: token count must be >= 0", ErrInvalid)
				}
			}
			tel.PromptTokens = u.PromptTokens
			tel.OutputTokens = u.OutputTokens
			tel.ThoughtTokens = u.ThoughtTokens
			tel.CachedTokens = u.CachedTokens
			tel.TotalTokens = u.TotalTokens
		}
	}

	notes := res.UncertaintyNotes
	if notes == nil {
		notes = []string{}
	}

	propTrim := bytes.TrimSpace(res.Proposal)
	hasProposal := len(propTrim) > 0 && !bytes.Equal(propTrim, []byte("null"))

	switch res.Status {
	case "completed":
		if res.FailureReason != "" {
			return ValidatedResult{}, fmt.Errorf("%w: completed result must not set failure_reason", ErrInvalid)
		}
		if !hasProposal {
			return ValidatedResult{}, fmt.Errorf("%w: completed result missing proposal", ErrInvalid)
		}
		if res.SnapshotID != hdr.SnapshotID || res.EvidenceContentDigest != expectedDigest {
			return ValidatedResult{}, fmt.Errorf("%w: completed result missing matching snapshot/digest", ErrInvalid)
		}
		propBytes, err := validateProposalAgainstFrozen(res.Proposal, hdr, expectedDigest)
		if err != nil {
			return ValidatedResult{}, err
		}
		return ValidatedResult{
			Status:          StatusCompleted,
			ModelVersion:    modelVer,
			FinishReason:    finReason,
			Telemetry:       tel,
			ProposalPayload: propBytes,
			Uncertainty:     notes,
		}, nil

	case "insufficient_evidence":
		if !allowedFailureReasons[res.FailureReason] {
			return ValidatedResult{}, fmt.Errorf("%w: invalid failure_reason %q", ErrInvalid, res.FailureReason)
		}
		if hasProposal {
			return ValidatedResult{}, fmt.Errorf("%w: insufficient_evidence must not include proposal", ErrInvalid)
		}
		return ValidatedResult{
			Status:        StatusInsufficientEvidence,
			FailureReason: res.FailureReason,
			ErrorDetail:   truncateSafe(res.ErrorDetail, 512),
			ModelVersion:  modelVer,
			FinishReason:  finReason,
			Telemetry:     tel,
			Uncertainty:   notes,
		}, nil

	case "failed":
		if !allowedFailureReasons[res.FailureReason] {
			return ValidatedResult{}, fmt.Errorf("%w: invalid failure_reason %q", ErrInvalid, res.FailureReason)
		}
		if hasProposal {
			return ValidatedResult{}, fmt.Errorf("%w: failed result must not include proposal", ErrInvalid)
		}
		mapped := StatusFailed
		switch res.FailureReason {
		case "timeout":
			mapped = StatusTimedOut
		case "provider_error":
			if tel.ModelRequestsInitiated != nil && *tel.ModelRequestsInitiated > 0 {
				mapped = StatusUncertain
			}
		}
		return ValidatedResult{
			Status:        mapped,
			FailureReason: res.FailureReason,
			ErrorDetail:   truncateSafe(res.ErrorDetail, 512),
			ModelVersion:  modelVer,
			FinishReason:  finReason,
			Telemetry:     tel,
			Uncertainty:   notes,
		}, nil

	default:
		return ValidatedResult{}, fmt.Errorf("%w: unsupported result status %q", ErrInvalid, res.Status)
	}
}

func validateProposalAgainstFrozen(raw json.RawMessage, hdr FrozenContextHeader, expectedDigest string) (json.RawMessage, error) {
	var p untrustedProposal
	if err := decodeDisallowUnknown(raw, &p); err != nil {
		return nil, fmt.Errorf("%w: invalid proposal JSON: %v", ErrInvalid, err)
	}
	if p.SchemaVersion != SchemaVersionV1 {
		return nil, fmt.Errorf("%w: proposal schema_version mismatch", ErrInvalid)
	}
	if p.IncidentID != hdr.IncidentID || p.OpeningEventID != hdr.OpeningEventID ||
		p.SnapshotID != hdr.SnapshotID || p.EvidenceContentDigest != expectedDigest {
		return nil, fmt.Errorf("%w: proposal identity/digest mismatch", ErrInvalid)
	}
	if !allowedAssessmentStatuses[p.AssessmentStatus] {
		return nil, fmt.Errorf("%w: disallowed assessment_status %q", ErrInvalid, p.AssessmentStatus)
	}
	if !allowedAffectedComponents[p.AffectedComponent] {
		return nil, fmt.Errorf("%w: disallowed affected_component %q", ErrInvalid, p.AffectedComponent)
	}
	if p.RootCauseSummary == "" || len(p.RootCauseSummary) > 1024 {
		return nil, fmt.Errorf("%w: invalid root_cause_summary length", ErrInvalid)
	}
	if len(p.DependencyPath) > 4 {
		return nil, fmt.Errorf("%w: dependency_path exceeds max 4 items", ErrInvalid)
	}
	if len(p.EvidenceCitations) > 32 {
		return nil, fmt.Errorf("%w: evidence_citations exceeds max 32 items", ErrInvalid)
	}
	if len(p.AlternativeHypotheses) > 8 {
		return nil, fmt.Errorf("%w: alternative_hypotheses exceeds max 8 items", ErrInvalid)
	}
	if len(p.UncertaintyNotes) > 16 {
		return nil, fmt.Errorf("%w: uncertainty_notes exceeds max 16 items", ErrInvalid)
	}
	if p.Confidence.Score == nil || math.IsNaN(*p.Confidence.Score) || math.IsInf(*p.Confidence.Score, 0) ||
		*p.Confidence.Score < 0 || *p.Confidence.Score > 1 {
		return nil, fmt.Errorf("%w: confidence.score must be finite in [0, 1]", ErrInvalid)
	}
	if p.Confidence.IsCalibratedProbability == nil || *p.Confidence.IsCalibratedProbability {
		return nil, fmt.Errorf("%w: confidence.is_calibrated_probability must be false", ErrInvalid)
	}
	if p.Confidence.Rationale == "" || len(p.Confidence.Rationale) > 512 {
		return nil, fmt.Errorf("%w: invalid confidence.rationale length", ErrInvalid)
	}
	if !allowedActionTypes[p.RecommendedAction.ActionType] {
		return nil, fmt.Errorf("%w: disallowed recommended_action.action_type %q", ErrInvalid, p.RecommendedAction.ActionType)
	}
	if p.RecommendedAction.Rationale == "" || len(p.RecommendedAction.Rationale) > 512 {
		return nil, fmt.Errorf("%w: invalid recommended_action.rationale length", ErrInvalid)
	}
	if unsafeTextPattern.MatchString(p.RecommendedAction.Rationale) {
		return nil, fmt.Errorf("%w: recommended_action.rationale contains disallowed URL or shell pattern", ErrInvalid)
	}
	if p.AssessmentStatus == "insufficient_evidence" && p.RecommendedAction.ActionType != "no_action_escalate" {
		return nil, fmt.Errorf("%w: insufficient_evidence must recommend no_action_escalate", ErrInvalid)
	}

	allowedTargets := map[string]bool{"none": true}
	allowedServices := map[string]bool{}
	for _, svc := range hdr.ConfiguredTopology.Services {
		allowedTargets[svc] = true
		allowedServices[svc] = true
	}
	for _, hop := range p.DependencyPath {
		if !allowedServices[hop] {
			return nil, fmt.Errorf("%w: dependency_path entry %q not in configured topology", ErrInvalid, hop)
		}
	}
	if !allowedTargets[p.RecommendedAction.TargetComponent] {
		return nil, fmt.Errorf("%w: target_component %q not in configured topology", ErrInvalid, p.RecommendedAction.TargetComponent)
	}

	byCitation := make(map[string]frozenMetricItem, len(hdr.ObservedFacts)+len(hdr.DerivedMetricSummaries))
	for _, item := range hdr.ObservedFacts {
		byCitation[item.CitationID] = item
	}
	for _, item := range hdr.DerivedMetricSummaries {
		byCitation[item.CitationID] = item
	}

	hasNumericSupport := false
	for _, cit := range p.EvidenceCitations {
		if !citationIDPattern.MatchString(cit.CitationID) {
			return nil, fmt.Errorf("%w: invalid citation_id format", ErrInvalid)
		}
		if !allowedQueryIDs[cit.QueryID] || !allowedMetricStatuses[cit.ReferencedStatus] {
			return nil, fmt.Errorf("%w: invalid citation query_id or status", ErrInvalid)
		}
		actual, ok := byCitation[cit.CitationID]
		if !ok {
			return nil, fmt.Errorf("%w: unknown or fabricated citation_id %s", ErrInvalid, cit.CitationID)
		}
		if cit.QueryID != actual.QueryID || cit.ReferencedStatus != actual.Status {
			return nil, fmt.Errorf("%w: citation metadata mismatch for %s", ErrInvalid, cit.CitationID)
		}
		if cit.ReferencedValue != nil {
			rv := *cit.ReferencedValue
			if math.IsNaN(rv) || math.IsInf(rv, 0) {
				return nil, fmt.Errorf("%w: non-finite referenced_value", ErrInvalid)
			}
			var vals []float64
			if actual.Summary != nil {
				for _, ptr := range []*float64{actual.Summary.Min, actual.Summary.Max, actual.Summary.Mean, actual.Summary.FirstValue, actual.Summary.LastValue} {
					if ptr != nil && !math.IsNaN(*ptr) && !math.IsInf(*ptr, 0) {
						vals = append(vals, *ptr)
					}
				}
			}
			for _, pt := range actual.BoundedSamples {
				if pt.Quality == "valid" && pt.Value != nil && !math.IsNaN(*pt.Value) && !math.IsInf(*pt.Value, 0) {
					vals = append(vals, *pt.Value)
				}
			}
			if len(vals) == 0 || !matchesAny(rv, vals) {
				return nil, fmt.Errorf("%w: citation referenced_value does not match frozen evidence", ErrInvalid)
			}
		}
		if cit.ReferencedTimestamp != "" {
			refT, err := time.Parse(time.RFC3339Nano, cit.ReferencedTimestamp)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid referenced_timestamp", ErrInvalid)
			}
			matched := false
			if actual.Summary != nil {
				for _, ts := range []string{actual.Summary.FirstTimestamp, actual.Summary.LastTimestamp} {
					if t, err := time.Parse(time.RFC3339Nano, ts); err == nil && t.Equal(refT) {
						matched = true
						break
					}
				}
			}
			if !matched {
				for _, pt := range actual.BoundedSamples {
					if t, err := time.Parse(time.RFC3339Nano, pt.Timestamp); err == nil && t.Equal(refT) {
						matched = true
						break
					}
				}
			}
			if !matched {
				return nil, fmt.Errorf("%w: citation referenced_timestamp not found in frozen evidence", ErrInvalid)
			}
		}
		if (actual.Status == "valid" || actual.Status == "partial") && actual.Summary != nil {
			hasNumericSupport = true
		}
	}

	if p.AssessmentStatus == "supported_hypothesis" && !hasNumericSupport {
		return nil, fmt.Errorf("%w: supported_hypothesis requires at least one valid numeric citation", ErrInvalid)
	}

	// Re-encode canonically as compact JSON object for durable storage.
	compacted, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("%w: re-encode validated proposal", ErrInvalid)
	}
	return compacted, nil
}

func matchesAny(target float64, candidates []float64) bool {
	for _, c := range candidates {
		diff := math.Abs(target - c)
		limit := math.Max(valueTolerance, 1e-6*math.Max(math.Abs(target), math.Abs(c)))
		if diff <= limit {
			return true
		}
	}
	return false
}

func decodeDisallowUnknown(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("trailing JSON data")
	}
	return nil
}

func truncateSafe(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
