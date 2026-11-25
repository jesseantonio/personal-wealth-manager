package logging

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestNewWithWriterEmitsJSONWithService(t *testing.T) {
	var buf bytes.Buffer
	log := NewWithWriter(&buf, "core")

	log.Info("order received", "correlationId", "ord-1")

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("log line is not JSON: %v (%q)", err, buf.String())
	}
	if line["service"] != "core" {
		t.Errorf("service = %v, want core", line["service"])
	}
	if line["correlationId"] != "ord-1" {
		t.Errorf("correlationId = %v, want ord-1", line["correlationId"])
	}
	if line["msg"] != "order received" {
		t.Errorf("msg = %v, want %q", line["msg"], "order received")
	}
}
