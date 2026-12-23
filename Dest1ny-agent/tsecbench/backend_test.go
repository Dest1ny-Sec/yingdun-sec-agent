package tsecbench

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/submit"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestDeliveryRevisesPartialAndAvoidsResubmitting(t *testing.T) {
	accepted := map[string]bool{}
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openapi/v1/challenges":
			json.NewEncoder(w).Encode([]Challenge{{UniqueCode: "test", FlagCount: 2, CorrectFlagCount: len(accepted), IsCompleted: len(accepted) == 2}})
		case "/openapi/v1/challenges/submit":
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			flag := body["flag"]
			calls[flag]++
			correct := flag == "one" || flag == "two"
			if correct {
				accepted[flag] = true
			}
			json.NewEncoder(w).Encode(SubmitResult{Correct: correct, CorrectFlagCount: len(accepted), TotalFlagCount: 2})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	board, err := core.OpenBoard(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer board.Close()
	b := Backend{Client: New(srv.URL, "test-token"), Code: "test", Journal: board}
	f := b.Submitter(core.Task{}, "identity")
	ctx := context.Background()
	for _, data := range []string{"wrong", "one"} {
		_, err = f.Submit(ctx, []byte(data))
		var revision submit.RejectedCandidate
		if !errors.As(err, &revision) {
			t.Fatalf("expected revision: %v", err)
		}
	}
	receipt, err := f.Submit(ctx, []byte("one\ntwo"))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.Verify(ctx, receipt); err != nil || !ok {
		t.Fatalf("verify %v %v", ok, err)
	}
	if calls["one"] != 1 {
		t.Fatalf("accepted flag replayed: %v", calls)
	}
}
func TestNoCredentialRedirectAndCloseConfirmation(t *testing.T) {
	received := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { received = true }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openapi/v1/challenges/close" {
			w.Write([]byte(`{"closed":false}`))
			return
		}
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer source.Close()
	c := New(source.URL, "secret")
	c.Attempts = 1
	if _, err := c.List(context.Background()); err == nil {
		t.Fatal("redirect accepted")
	}
	if received {
		t.Fatal("redirect followed")
	}
	if err := c.Close(context.Background(), "test"); err == nil {
		t.Fatal("unconfirmed close accepted")
	}
}
