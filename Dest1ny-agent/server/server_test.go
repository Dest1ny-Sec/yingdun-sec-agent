package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/destiny/destiny-agent/core"
)

func newBoardWithData(t *testing.T) (string, core.Finding) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	board, err := core.OpenBoard(path)
	if err != nil {
		t.Fatal(err)
	}
	defer board.Close()
	ctx := context.Background()
	_, _ = board.CreateFact(ctx, core.Fact{Description: "发现 /api/order", Source: "intent:x"})
	f := core.Finding{
		Title: "订单 IDOR", Severity: core.SeverityHigh, Status: core.FindingConfirmed,
		Target: "https://t/api", Evidence: "returned victim data", Impact: "read others' orders",
		Reproduction: "1. login 2. GET", Reason: "confirmed data access",
	}
	if _, err := board.CreateFinding(ctx, f); err != nil {
		t.Fatal(err)
	}
	if _, err := board.CreateFinding(ctx, core.Finding{
		Title: "缺少 HSTS", Severity: core.SeverityInfo, Status: core.FindingDismissed,
		Target: "https://t", Reason: "phenomenon",
	}); err != nil {
		t.Fatal(err)
	}
	return path, f
}

func TestStateEndpointCounts(t *testing.T) {
	db, _ := newBoardWithData(t)
	s := New(Config{StateDB: db, Task: core.Task{Mode: core.ModePentest, Objective: "评估"}})
	req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	var snap snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Confirmed != 1 || snap.Dismissed != 1 || snap.Pending != 0 {
		t.Fatalf("counts = %+v", snap)
	}
	// Highest severity first.
	if len(snap.Findings) < 2 || snap.Findings[0].Severity != core.SeverityHigh {
		t.Fatalf("findings not ranked: %+v", snap.Findings)
	}
}

func TestReportEndpoint(t *testing.T) {
	db, _ := newBoardWithData(t)
	s := New(Config{StateDB: db, Task: core.Task{Mode: core.ModePentest, Objective: "评估 target"}})
	req := httptest.NewRequest(http.MethodGet, "/api/report", nil)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	body := w.Body.String()
	for _, want := range []string{"# 安全评估报告", "订单 IDOR", "已排除项"} {
		if !strings.Contains(body, want) {
			t.Fatalf("report missing %q", want)
		}
	}
}

func TestIndexServed(t *testing.T) {
	s := New(Config{StateDB: filepath.Join(t.TempDir(), "x.db")})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "隐盾安全 Agent") {
		t.Fatalf("index status=%d", w.Code)
	}
}

func TestLaunchRequiresHandler(t *testing.T) {
	s := New(Config{StateDB: filepath.Join(t.TempDir(), "x.db")})
	req := httptest.NewRequest(http.MethodPost, "/api/launch", strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501 when Launch is unset", w.Code)
	}
}

func TestLaunchRejectsBadJSON(t *testing.T) {
	s := New(Config{
		StateDB: filepath.Join(t.TempDir(), "x.db"),
		Launch:  func(context.Context, core.Task) error { return nil },
	})
	req := httptest.NewRequest(http.MethodPost, "/api/launch", strings.NewReader(`{bad`))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}
