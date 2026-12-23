package workflow

import (
	"context"
	"encoding/json"
	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/supervisor"
	"github.com/destiny/destiny-agent/worker"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type tinyPlanner struct{ calls int }

func (p *tinyPlanner) Complete(_ context.Context, phase, _, _ string) (string, error) {
	p.calls++
	if p.calls == 1 {
		return `{"kind":"intents","intents":[{"key":"write","description":"write candidate"}]}`, nil
	}
	return `{"kind":"complete"}`, nil
}

type tinyWriter struct{ root string }

func (w tinyWriter) Execute(_ context.Context, _ core.Intent, _ core.Board) (worker.Conclusion, error) {
	err := os.WriteFile(filepath.Join(w.root, "candidate.txt"), []byte("verified content"), 0600)
	return worker.Conclusion{Text: "candidate written"}, err
}
func TestWorkflowAutomaticallyReconcilesRemoteSideEffect(t *testing.T) {
	var mu sync.Mutex
	posts := 0
	records := map[string]map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPost {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			key := r.Header.Get("Idempotency-Key")
			records[key] = map[string]any{"accepted": true, "key": key, "sha256": payload["sha256"]}
			posts++
			w.WriteHeader(503)
			return
		}
		record, ok := records[r.URL.Query().Get("key")]
		if !ok {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(record)
	}))
	defer server.Close()
	root := t.TempDir()
	b, err := core.OpenBoard(filepath.Join(root, "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	task := core.Task{Objective: "create content", Acceptance: []string{"contains:candidate.txt:verified content"}, Submission: "submit to service", Delivery: &core.Delivery{Source: "candidate.txt", HTTP: &core.HTTPDelivery{URL: server.URL + "/submit", LookupURL: server.URL + "/lookup?key={key}", SuccessPath: "accepted", KeyPath: "key", DigestPath: "sha256", Idempotent: true}}}
	a := &Agent{Board: b, Provider: &tinyPlanner{}, Executor: tinyWriter{root}, Root: root, Policy: supervisor.Policy{Attempts: 3, Backoff: time.Nanosecond}}
	state, err := (core.Engine{Agent: a, StatePath: filepath.Join(root, "state.json")}).Run(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if state.Phase != "done" || posts != 1 {
		t.Fatal(state, posts)
	}
	events, err := b.Events(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	retry := false
	for _, e := range events {
		if e.Kind == "retry" {
			retry = true
		}
	}
	if !retry {
		t.Fatal("transient failure was not recovered")
	}
}
