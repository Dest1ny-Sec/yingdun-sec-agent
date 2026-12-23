package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/executor"
)

func TestRealHarnessPlansWritesVerifiesAndDelivers(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		index := calls.Add(1)
		message := map[string]any{"role": "assistant"}
		finish := "stop"
		switch index {
		case 1:
			message["content"] = `{"kind":"intents","intents":[{"description":"write candidate.txt containing checked artifact"}]}`
		case 2:
			message["content"] = nil
			message["tool_calls"] = []any{map[string]any{"id": "write1", "type": "function", "function": map[string]any{"name": "Write", "arguments": `{"file_path":"candidate.txt","content":"checked artifact"}`}}}
			finish = "tool_calls"
		case 3:
			message["content"] = `{"status":"done","result":"created candidate.txt","checkpoint":"candidate.txt is ready"}`
		case 4:
			message["content"] = `{"kind":"complete","summary":"artifact produced"}`
		default:
			t.Errorf("unexpected model call %d", index)
			http.Error(w, "unexpected", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": fmt.Sprint(index), "object": "chat.completion", "model": "test", "choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}}, "usage": map[string]int{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}})
	}))
	defer server.Close()
	provider, err := llm.NewProvider(llm.Config{Format: llm.FormatOpenAI, BaseURL: server.URL, APIKey: "test", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	board, err := core.OpenBoard(filepath.Join(dir, "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer board.Close()
	p := executor.NewToolProvider(executor.Config{Provider: provider, WorkDir: dir, Tools: executor.FileTools()})
	a := &Agent{Board: board, Provider: p, Executor: p.Executor, Root: dir}
	task := core.Task{Objective: "produce checked artifact", Acceptance: []string{"contains:candidate.txt:checked artifact"}, Submission: "save delivery", Delivery: &core.Delivery{Source: "candidate.txt", Destination: "final output.txt"}}
	engine := core.Engine{Agent: a, StatePath: filepath.Join(dir, "state.json")}
	state, err := engine.Run(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if state.Phase != "done" {
		t.Fatal(state)
	}
	b, err := os.ReadFile(filepath.Join(dir, "final output.txt"))
	if err != nil || string(b) != "checked artifact" {
		t.Fatal(string(b), err)
	}
	g, err := board.Graph(context.Background())
	if err != nil || len(g.Intents) != 1 || g.Intents[0].Status != core.IntentConcluded {
		t.Fatal(g, err)
	}
	before := calls.Load()
	if _, err := engine.Run(context.Background(), task); err != nil || calls.Load() != before {
		t.Fatal("completed task repeated", err)
	}
	// Simulate crash after file delivery but before Engine's done state was saved.
	state.Phase = "reconcile"
	b, _ = json.Marshal(state)
	if err := os.WriteFile(engine.StatePath, b, 0600); err != nil {
		t.Fatal(err)
	}
	// Even if the source changed, reconciliation must use the accepted snapshot.
	if err := os.WriteFile(filepath.Join(dir, "candidate.txt"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "final output.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Run(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "final output.txt"))
	if string(b) != "checked artifact" || calls.Load() != before {
		t.Fatal("reconcile used changed source or called model", string(b))
	}
}
