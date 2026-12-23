package executor

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Autumn-27/norma/llm"
	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/worker"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestSliceSettlesWithoutLosingKnownWrite(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		message := map[string]any{"role": "assistant"}
		finish := "stop"
		if n == 1 {
			message["content"] = nil
			message["tool_calls"] = []any{map[string]any{"id": "w", "type": "function", "function": map[string]any{"name": "Write", "arguments": `{"file_path":"evidence.txt","content":"observed"}`}}}
			finish = "tool_calls"
		} else {
			message["content"] = `{"status":"continue","checkpoint":"evidence.txt written; next verify prerequisite","result":"observed"}`
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": "slice", "object": "chat.completion", "model": "test", "choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}}})
	}))
	defer srv.Close()
	p, err := llm.NewProvider(llm.Config{Format: llm.FormatOpenAI, BaseURL: srv.URL, APIKey: "test", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	board, err := core.OpenBoard(filepath.Join(dir, "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer board.Close()
	e := New(Config{Provider: p, Adaptive: true, MaxTurns: 1, Tools: FileTools(), WorkDir: dir})
	_, err = e.Execute(context.Background(), core.Intent{ID: "i", Description: "inspect"}, board)
	if !errors.Is(err, worker.ErrContinue) {
		t.Fatalf("expected resumable slice, got %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "evidence.txt")); err != nil || string(data) != "observed" {
		t.Fatal("artifact lost", err)
	}
	if _, err = board.GetCheckpoint(context.Background(), "intent:i"); err != nil {
		t.Fatal("checkpoint lost", err)
	}
	if pending, err := board.PendingActions(context.Background()); err != nil || len(pending) != 0 {
		t.Fatalf("unsettled write %v %v", pending, err)
	}
}
