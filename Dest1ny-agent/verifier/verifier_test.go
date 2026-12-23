package verifier

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestMechanicalAcceptsAll(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "delivery.txt"), []byte("bubble sort\nO(n^2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v, err := Mechanical{}.Validate(context.Background(), AcceptanceTask{
		Root: dir,
		Acceptance: []string{
			"file:delivery.txt",
			"contains:delivery.txt:bubble sort",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Accepted {
		t.Fatalf("expected accepted, got %+v", v.Reasons)
	}
}

func TestMechanicalRejectsMissingArtifact(t *testing.T) {
	dir := t.TempDir()
	v, err := Mechanical{}.Validate(context.Background(), AcceptanceTask{
		Root:       dir,
		Acceptance: []string{"file:does_not_exist.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if v.Accepted {
		t.Fatalf("expected rejection, got %+v", v.Reasons)
	}
}

func TestMechanicalRejectsUnknownCriterion(t *testing.T) {
	dir := t.TempDir()
	v, err := Mechanical{}.Validate(context.Background(), AcceptanceTask{
		Root:       dir,
		Acceptance: []string{"some free-form prose that has no checker"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Fail closed: an unverifiable criterion must never auto-pass.
	if v.Accepted {
		t.Fatalf("unknown criterion must fail closed, got %+v", v.Reasons)
	}
}

func TestMechanicalContainsSubstring(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "out.txt"), []byte("line1\nflag{secret}\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v, _ := Mechanical{}.Validate(context.Background(), AcceptanceTask{
		Root:       dir,
		Acceptance: []string{"contains:out.txt:flag{secret}"},
	})
	if !v.Accepted {
		t.Fatalf("expected contains to pass, got %+v", v.Reasons)
	}

	v2, _ := Mechanical{}.Validate(context.Background(), AcceptanceTask{
		Root:       dir,
		Acceptance: []string{"contains:out.txt:no_such_marker"},
	})
	if v2.Accepted {
		t.Fatalf("expected missing substring to fail, got %+v", v2.Reasons)
	}
}

func TestHTTPURLWithPortAndExplicitStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201) }))
	defer srv.Close()
	v, err := (Mechanical{}).Validate(context.Background(), AcceptanceTask{Acceptance: []string{"http:" + srv.URL + "/path|201"}})
	if err != nil || !v.Accepted {
		t.Fatal(v, err)
	}
}
func TestCanceledHTTPCheck(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (Mechanical{}).Validate(ctx, AcceptanceTask{Acceptance: []string{"http:https://example.invalid"}}); err == nil {
		t.Fatal("ignored cancellation")
	}
}
