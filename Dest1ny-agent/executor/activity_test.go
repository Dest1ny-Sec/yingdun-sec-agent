package executor

import (
	"context"
	"fmt"
	"github.com/destiny/destiny-agent/core"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeNudgeIsPersistedAndInjectedBeforeTool(t *testing.T) {
	b, err := core.OpenBoard(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()
	if _, err := b.CreateIntent(ctx, core.Intent{ID: "i1", Description: "step"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Send(ctx, "i1", "nudge", "reuse newly confirmed result"); err != nil {
		t.Fatal(err)
	}
	h := newActivity(b, "i1", FileTools())
	blocked, msg, _ := h.PreToolUse(ctx, "Read", []byte(`{"file_path":"a"}`))
	if !blocked || !strings.Contains(msg, "newly confirmed") {
		t.Fatal(blocked, msg)
	}
	pending, err := b.Messages(ctx, "i1")
	if err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	g, err := b.Graph(ctx)
	if err != nil || len(g.Checkpoints) != 1 {
		t.Fatal("control lost across restart", g, err)
	}
}
func TestRuntimeCancelCancelsSessionAtSafeBoundary(t *testing.T) {
	b, err := core.OpenBoard(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := b.CreateIntent(ctx, core.Intent{ID: "i1", Description: "step"}); err != nil {
		t.Fatal(err)
	}
	h := newActivity(b, "i1", FileTools())
	h.cancelRun = cancel
	if err := b.Send(ctx, "i1", "cancel", "step superseded"); err != nil {
		t.Fatal(err)
	}
	blocked, _, _ := h.PreToolUse(ctx, "Write", []byte(`{"file_path":"a","content":"b"}`))
	if !blocked || ctx.Err() == nil || h.hasWrites() {
		t.Fatal("cancel did not stop before mutation")
	}
}
func TestRecoveryRestoresMoreThanFourUnappliedInstructions(t *testing.T) {
	b, err := core.OpenBoard(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()
	_, _ = b.CreateIntent(ctx, core.Intent{ID: "i", Description: "step"})
	for n := 0; n < 8; n++ {
		if err := b.Send(ctx, "i", "nudge", fmt.Sprintf("instruction-%d", n)); err != nil {
			t.Fatal(err)
		}
	}
	first := newActivity(b, "i", FileTools())
	text, err := first.mail(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(text, "Planner instruction #") != 8 {
		t.Fatal(text)
	}
	// Recreate the session before any model acknowledgement. All eight must be restored.
	recovered := newActivity(b, "i", FileTools())
	text, err = recovered.mail(ctx)
	if err != nil || strings.Count(text, "Planner instruction #") != 8 {
		t.Fatal(text, err)
	}
	pending, _ := b.UnappliedControls(ctx, "i")
	ids := []int64{}
	for _, m := range pending {
		ids = append(ids, m.ID)
	}
	if err := b.ApplyControls(ctx, "i", ids); err != nil {
		t.Fatal(err)
	}
	text, err = newActivity(b, "i", FileTools()).mail(ctx)
	if err != nil || text != "" {
		t.Fatal("applied instructions replayed", text, err)
	}
}
