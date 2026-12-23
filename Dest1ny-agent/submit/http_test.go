package submit

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/destiny/destiny-agent/core"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestHTTPLostResponseReconcilesWithoutDuplicate(t *testing.T) {
	var mu sync.Mutex
	posts := 0
	records := map[string]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			posts++
			key := r.Header.Get("Idempotency-Key")
			records[key] = map[string]any{"accepted": true, "key": key, "sha256": body["sha256"]}
			w.WriteHeader(503)
			return
		}
		key := r.URL.Query().Get("key")
		record, ok := records[key]
		if !ok {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(record)
	}))
	defer srv.Close()
	h := HTTP{Identity: "task-one", Config: core.HTTPDelivery{URL: srv.URL + "/submit", LookupURL: srv.URL + "/lookup?key={key}", SuccessPath: "accepted", KeyPath: "key", DigestPath: "sha256", Idempotent: true}}
	payload := []byte("artifact")
	receipt := h.Receipt(payload)
	if ok, err := h.Verify(context.Background(), receipt); err != nil || ok {
		t.Fatal(ok, err)
	}
	if _, err := h.Submit(context.Background(), payload); err == nil {
		t.Fatal("expected transport failure after server applied request")
	}
	if ok, err := h.Verify(context.Background(), receipt); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if posts != 1 {
		t.Fatal("duplicate external action", posts)
	}
}
func TestHTTPBusinessPendingAndDigestMismatch(t *testing.T) {
	var mu sync.Mutex
	state := map[string]any{"accepted": false}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(w).Encode(state)
	}))
	defer srv.Close()
	h := HTTP{Config: core.HTTPDelivery{URL: srv.URL, LookupURL: srv.URL + "?key={key}", SuccessPath: "accepted", KeyPath: "key", DigestPath: "sha256", Idempotent: true}}
	receipt := h.Receipt([]byte("a"))
	if ok, err := h.Verify(context.Background(), receipt); ok || !errors.Is(err, ErrPending) {
		t.Fatal("HTTP200 was incorrectly accepted", ok, err)
	}
	mu.Lock()
	state["accepted"] = true
	state["key"] = "wrong"
	state["sha256"] = "wrong"
	mu.Unlock()
	if ok, err := h.Verify(context.Background(), receipt); ok || err == nil {
		t.Fatal("mismatched receipt accepted")
	}
}
func TestHTTPRequiresIdempotencyContract(t *testing.T) {
	if err := (HTTP{Config: core.HTTPDelivery{URL: "https://example.invalid"}}).Validate(); err == nil {
		t.Fatal("unsafe API contract accepted")
	}
}
