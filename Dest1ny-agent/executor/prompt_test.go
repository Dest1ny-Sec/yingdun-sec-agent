package executor

import (
	"context"
	"encoding/json"
	"github.com/Autumn-27/norma/llm"
	"github.com/destiny/destiny-agent/core"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCheckpointAppearsOnceAndControlsAreExplicitlyApplied(t *testing.T) {
	b, err := core.OpenBoard(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()
	_, _ = b.CreateIntent(ctx, core.Intent{ID: "i", Description: "step"})
	_ = b.SetCheckpoint(ctx, "intent:i", []byte(`{"checkpoint":"unique-recovery-note"}`))
	for _, body := range []string{"use result A", "use result B"} {
		if err := b.Send(ctx, "i", "nudge", body); err != nil {
			t.Fatal(err)
		}
	}
	messages, _ := b.UnappliedControls(ctx, "i")
	ids := []int64{}
	for _, m := range messages {
		ids = append(ids, m.ID)
	}
	args, _ := json.Marshal(map[string]any{"ids": ids, "checkpoint": "updated plan includes A and B"})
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
			text, _ := json.Marshal(request["messages"])
			if strings.Count(string(text), "unique-recovery-note") != 1 {
				t.Error("checkpoint duplicated or missing", string(text))
			}
			message["content"] = nil
			message["tool_calls"] = []any{map[string]any{"id": "ack1", "type": "function", "function": map[string]any{"name": "ack_controls", "arguments": string(args)}}}
			finish = "tool_calls"
		case 2:
			message["content"] = `{"status":"done","result":"instructions incorporated","checkpoint":"updated plan retained"}`
		default:
			t.Error("unexpected model call", index)
			http.Error(w, "unexpected", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "test", "object": "chat.completion", "model": "test", "choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}}, "usage": map[string]int{"prompt_tokens": 1, "completion_tokens": 1}})
	}))
	defer server.Close()
	provider, err := llm.NewProvider(llm.Config{Format: llm.FormatOpenAI, BaseURL: server.URL, APIKey: "test", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	ex := New(Config{Provider: provider, Tools: FileTools(), WorkDir: t.TempDir()})
	out, err := ex.Execute(ctx, core.Intent{ID: "i", Description: "step"}, b)
	if err != nil || out.Text != "instructions incorporated" {
		t.Fatal(out, err)
	}
	pending, err := b.UnappliedControls(ctx, "i")
	if err != nil || len(pending) != 0 {
		t.Fatal("model acknowledgement did not update durable inbox", pending, err)
	}
}
