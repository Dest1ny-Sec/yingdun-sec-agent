// Package worker drives the exploration of one intent.
//
// It is the Go distillation of yingdun's worker.py: a worker claims one
// intent (CAS), executes a tool loop, then concludes the intent into a fact
// or fails it as a dead end. Workers never talk to each other — they
// coordinate only through the board (stigmergy).
//
// The LLM+tool loop is behind an Executor interface so M3 can run a scripted
// loop, and a later milestone swaps in a live LLM + MCP tool loop without
// touching the claim/conclude lifecycle here.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/destiny/destiny-agent/verifier"
	"time"

	"github.com/destiny/destiny-agent/core"
)

var ErrContinue = errors.New("worker checkpointed; continue same intent")

// Executor drives one intent's exploration and returns the conclusion text
// plus a dead-end flag. Implementations own the actual LLM turns and tool
// calls; the worker only owns the board lifecycle around them.
type Executor interface {
	Execute(ctx context.Context, intent core.Intent, board core.Board) (Conclusion, error)
}

// Conclusion is what the executor learned from one intent.
type Conclusion struct {
	Text    string // the concluded fact description (empty => dead end)
	DeadEnd bool   // true => fail the intent, do not write a fact
}

// Worker drives one intent to a terminal board state.
type Worker struct {
	Board    core.Board
	Executor Executor
	WorkDir  string
	Name     string
}

// Work claims the intent, executes it, and concludes/fails it. It returns
// the concluded fact (nil if the intent was already claimed by someone else
// or was a dead end).
func (w *Worker) Work(ctx context.Context, intent core.Intent) (*core.Fact, error) {
	if w.Board == nil || w.Executor == nil {
		return nil, errors.New("worker: nil board or executor")
	}
	id := intent.ID
	if err := w.Board.Claim(ctx, id, w.Name); err != nil {
		if errors.Is(err, core.ErrIntentClaimed) {
			return nil, nil // another worker owns it; skip silently
		}
		return nil, fmt.Errorf("claim %s: %w", id, err)
	}

	// Release on any early return so a crash/cancel never strands the
	// intent in "claimed" forever (yingdun's shield+release).
	concluded := false
	defer func() {
		if !concluded {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = w.Board.Release(cleanup, id, w.Name)
		}
	}()

	concl, err := w.Executor.Execute(ctx, intent, w.Board)
	if err != nil {
		return nil, fmt.Errorf("execute %s: %w", id, err)
	}

	if concl.DeadEnd || concl.Text == "" {
		if err := w.Board.Fail(ctx, id, w.Name); err != nil {
			return nil, fmt.Errorf("fail %s: %w", id, err)
		}
		concluded = true
		return nil, nil
	}

	if len(intent.Acceptance) > 0 {
		v, err := (verifier.Mechanical{}).Validate(ctx, verifier.AcceptanceTask{Root: w.WorkDir, Acceptance: intent.Acceptance})
		if err != nil {
			return nil, err
		}
		if !v.Accepted {
			b, _ := json.Marshal(v)
			if err := w.Board.SetCheckpoint(ctx, "intent:"+id, b); err != nil {
				return nil, err
			}
			return nil, ErrContinue
		}
	}
	f, err := w.Board.Conclude(ctx, id, w.Name, concl.Text)
	if err != nil {
		if errors.Is(err, core.ErrControlsPending) {
			return nil, ErrContinue
		}
		return nil, fmt.Errorf("conclude %s: %w", id, err)
	}
	concluded = true
	return f, nil
}
