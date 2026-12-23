package tsecbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestListDecodesChallenges(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get(HeaderName); got != "tok" {
			t.Errorf("token header = %q", got)
		}
		if r.URL.Path != "/openapi/v1/challenges" || r.Method != http.MethodGet {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		writeJSON(w, 200, []map[string]any{
			{"unique_code": "web_01", "flag_count": 2, "correct_flag_count": 1,
				"is_completed": false, "container_status": "available", "container_addr": []string{"10.0.1.5:8080"}},
		})
	}))
	defer srv.Close()

	c := New(srv.URL, "tok")
	got, err := c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].UniqueCode != "web_01" || got[0].Remaining() != 1 || !got[0].Available() {
		t.Fatalf("list = %+v", got)
	}
}

func TestBusinessErrorIsTyped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, map[string]any{"code": "challenge_not_found", "message": "gone", "detail": map[string]any{}})
	}))
	defer srv.Close()

	_, err := New(srv.URL, "tok").Start(context.Background(), "nope")
	if !IsCode(err, CodeChallengeNotFound) {
		t.Fatalf("err = %v, want challenge_not_found", err)
	}
	var be *Error
	if !errors.As(err, &be) || be.Status != 404 {
		t.Fatalf("not a typed *Error: %v", err)
	}
	if be.Retriable() {
		t.Fatal("challenge_not_found must not be retriable")
	}
}

func TestResourceUnavailableIsRetried(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			writeJSON(w, 503, map[string]any{"code": "resource_unavailable", "message": "busy", "detail": map[string]any{}})
			return
		}
		writeJSON(w, 200, map[string]any{"unique_code": "c1", "container_addr": []string{"1.2.3.4:80"}})
	}))
	defer srv.Close()

	c := New(srv.URL, "tok")
	c.Backoff = 0 // the client floors at 1s; tests only assert attempt count
	addrs, err := c.Start(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(addrs) != 1 {
		t.Fatalf("calls=%d addrs=%v", calls, addrs)
	}
}

func TestInvalidStateNotRetried(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		writeJSON(w, 409, map[string]any{"code": "invalid_state", "message": "ended", "detail": map[string]any{}})
	}))
	defer srv.Close()

	_, err := New(srv.URL, "tok").Start(context.Background(), "c1")
	if !IsCode(err, CodeInvalidState) {
		t.Fatalf("err = %v", err)
	}
	if calls != 1 {
		t.Fatalf("invalid_state was retried %d times", calls)
	}
}

func TestSubmitDuplicateIsTyped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 409, map[string]any{"code": "duplicate", "message": "already", "detail": map[string]any{}})
	}))
	defer srv.Close()

	_, err := New(srv.URL, "tok").Submit(context.Background(), "c1", "flag{x}")
	if !IsCode(err, CodeDuplicate) {
		t.Fatalf("err = %v, want duplicate", err)
	}
}

func TestSubmitRejectsBadFlagLength(t *testing.T) {
	c := New("http://127.0.0.1:1", "tok")
	if _, err := c.Submit(context.Background(), "c1", ""); err == nil || !strings.Contains(err.Error(), "1..4096") {
		t.Fatalf("err = %v", err)
	}
	long := strings.Repeat("a", 4097)
	if _, err := c.Submit(context.Background(), "c1", long); err == nil {
		t.Fatal("oversized flag accepted")
	}
}

func TestFrameworkValidationErrorDecoded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 422, map[string]any{"detail": []map[string]any{{"loc": []string{"body", "flag"}, "msg": "too short"}}})
	}))
	defer srv.Close()

	c := New(srv.URL, "tok")
	// Bypass the local length guard by submitting a valid-length flag.
	_, err := c.Submit(context.Background(), "c1", "x")
	var be *Error
	if !errors.As(err, &be) || be.Status != 422 {
		t.Fatalf("err = %v", err)
	}
}
