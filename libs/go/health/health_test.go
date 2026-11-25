package health

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newServer(checks map[string]Check) *httptest.Server {
	mux := http.NewServeMux()
	Register(mux, checks)
	return httptest.NewServer(mux)
}

func TestHealthAlwaysOK(t *testing.T) {
	srv := newServer(map[string]Check{
		"db": func(context.Context) error { return errors.New("down") },
	})
	defer srv.Close()

	if err := Probe(t.Context(), srv.URL+"/health", time.Second); err != nil {
		t.Fatalf("/health should not depend on checks: %v", err)
	}
}

func TestReadyOKWhenAllChecksPass(t *testing.T) {
	srv := newServer(map[string]Check{
		"db":   func(context.Context) error { return nil },
		"nats": func(context.Context) error { return nil },
	})
	defer srv.Close()

	if err := Probe(t.Context(), srv.URL+"/ready", time.Second); err != nil {
		t.Fatalf("/ready = %v, want 200", err)
	}
}

func TestReadyUnavailableWhenACheckFails(t *testing.T) {
	srv := newServer(map[string]Check{
		"db":   func(context.Context) error { return nil },
		"nats": func(context.Context) error { return errors.New("connection refused") },
	})
	defer srv.Close()

	err := Probe(t.Context(), srv.URL+"/ready", time.Second)
	if err == nil {
		t.Fatal("/ready should fail when a check fails")
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/ready", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
}

func TestProbeFailsWhenServerIsDown(t *testing.T) {
	if err := Probe(t.Context(), "http://127.0.0.1:1/health", 200*time.Millisecond); err == nil {
		t.Fatal("Probe should fail when nothing is listening")
	}
}
