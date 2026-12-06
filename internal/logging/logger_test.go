package logging

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestNewTextLogger(t *testing.T) {
	var output bytes.Buffer
	logger, err := New(Config{Level: "debug", Format: "text", Output: &output})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	logger.Debug("test event", "component", "unit-test")
	if !strings.Contains(output.String(), "test event") {
		t.Fatalf("expected log message in output, got %q", output.String())
	}
}

func TestNewJSONLogger(t *testing.T) {
	var output bytes.Buffer
	logger, err := New(Config{Level: "info", Format: "json", Output: &output})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	logger.Info("deployment started", "environment", "test")
	var record map[string]any
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatalf("logger did not emit valid JSON: %v; output=%q", err, output.String())
	}
	if record["msg"] != "deployment started" {
		t.Fatalf("msg = %v, want deployment started", record["msg"])
	}
}

func TestNewRejectsInvalidLevel(t *testing.T) {
	_, err := New(Config{Level: "verbose", Format: "text"})
	if err == nil {
		t.Fatal("expected invalid log level to fail")
	}
}

func TestNewRejectsInvalidFormat(t *testing.T) {
	_, err := New(Config{Level: "info", Format: "xml"})
	if err == nil {
		t.Fatal("expected invalid log format to fail")
	}
}
