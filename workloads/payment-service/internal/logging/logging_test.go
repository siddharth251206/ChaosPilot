package logging

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestNew(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger, err := New(&buf, "info")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	logger.Debug("ignored debug message")
	logger.Info("recorded info message", "component", "payment-service")

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("expected valid JSON log line, got %q: %v", buf.String(), err)
	}
	if entry["msg"] != "recorded info message" {
		t.Fatalf("got msg=%v, want %q", entry["msg"], "recorded info message")
	}
	if entry["component"] != "payment-service" {
		t.Fatalf("got component=%v, want %q", entry["component"], "payment-service")
	}
}

func TestNewValidationErrors(t *testing.T) {
	t.Parallel()

	if _, err := New(nil, "info"); err == nil {
		t.Fatal("expected error for nil writer, got nil")
	}

	var buf bytes.Buffer
	if _, err := New(&buf, "verbose"); err == nil {
		t.Fatal("expected error for unsupported log level, got nil")
	}
}
