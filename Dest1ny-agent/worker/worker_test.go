package worker

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/destiny/destiny-agent/core"
)

// fixedExecutor returns a fixed conclusion.
type fixedExecutor struct{ concl Conclusion }

func (f fixedExecutor) Execute(_ context.Context, _ core.Intent, _ core.Board) (Conclusion, error) {
	return f.concl, nil
}

// errExecutor always errors.
type errExecutor struct{}

func (errExecutor) Execute(_ context.Context, _ core.Intent, _ core.Board) (Conclusion, error) {
	return Conclusion{}, errors.New("boom")
}

func newBoard(t *testing.T) *core.SQLiteBoard {
	t.Helper()
	b, err := core.OpenBoard(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestWorkConcludes(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	id, _ := b.CreateIntent(ctx, core.Intent{Description: "explore", Creator: "reason"})
	w := Worker{Board: b, Executor: fixedExecutor{Conclusion{Text: "found X"}}, Name: "w1"}

	f, err := w.Work(ctx, core.Intent{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if f == nil || f.Description != "found X" {
		t.Fatalf("fact = %+v", f)
	}
	it, _ := b.GetIntent(ctx, id)
	if it.Status != core.IntentConcluded {
		t.Fatalf("intent status = %s", it.Status)
	}
}

func TestWorkDeadEndFails(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	id, _ := b.CreateIntent(ctx, core.Intent{Description: "explore", Creator: "reason"})
	w := Worker{Board: b, Executor: fixedExecutor{Conclusion{DeadEnd: true}}, Name: "w1"}

	f, err := w.Work(ctx, core.Intent{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if f != nil {
		t.Fatalf("dead end must not conclude a fact, got %+v", f)
	}
	it, _ := b.GetIntent(ctx, id)
	if it.Status != core.IntentFailed {
		t.Fatalf("intent status = %s, want failed", it.Status)
	}
}

func TestWorkExecutorErrorReleases(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	id, _ := b.CreateIntent(ctx, core.Intent{Description: "explore", Creator: "reason"})
	w := Worker{Board: b, Executor: errExecutor{}, Name: "w1"}

	if _, err := w.Work(ctx, core.Intent{ID: id}); err == nil {
		t.Fatal("expected executor error")
	}
	// The intent must be released back to open (not stranded "claimed").
	it, _ := b.GetIntent(ctx, id)
	if it.Status != core.IntentOpen || it.Worker != "" {
		t.Fatalf("intent after error = %+v, want open and unclaimed", it)
	}
}

func TestWorkSkipsAlreadyClaimed(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	id, _ := b.CreateIntent(ctx, core.Intent{Description: "explore", Creator: "reason"})
	_ = b.Claim(ctx, id, "someone-else")

	w := Worker{Board: b, Executor: fixedExecutor{Conclusion{Text: "mine"}}, Name: "w1"}
	f, err := w.Work(ctx, core.Intent{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if f != nil {
		t.Fatalf("claimed-by-other intent must be skipped, got fact %+v", f)
	}
	it, _ := b.GetIntent(ctx, id)
	if it.Worker != "someone-else" || it.Status != core.IntentClaimed {
		t.Fatalf("intent was mutated by a loser worker: %+v", it)
	}
}

type cancelExecutor struct{ cancel context.CancelFunc }

func (e cancelExecutor) Execute(ctx context.Context, _ core.Intent, _ core.Board) (Conclusion, error) {
	e.cancel()
	return Conclusion{}, ctx.Err()
}
func TestCancellationReleasesUsingLiveCleanupContext(t *testing.T) {
	b := newBoard(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id, _ := b.CreateIntent(ctx, core.Intent{Description: "step"})
	w := Worker{Board: b, Executor: cancelExecutor{cancel}, Name: "w"}
	if _, err := w.Work(ctx, core.Intent{ID: id}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	it, err := b.GetIntent(context.Background(), id)
	if err != nil || it.Status != core.IntentOpen {
		t.Fatal(it, err)
	}
}
