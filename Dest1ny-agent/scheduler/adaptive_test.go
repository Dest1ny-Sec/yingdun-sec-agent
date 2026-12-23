package scheduler

import (
	"context"
	"errors"
	"fmt"
	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/planner"
	"github.com/destiny/destiny-agent/worker"
	"testing"
)

type varyingExecutor struct{ n int }

func (e *varyingExecutor) Execute(ctx context.Context, i core.Intent, b core.Board) (worker.Conclusion, error) {
	e.n++
	if err := b.SetCheckpoint(ctx, "intent:"+i.ID, []byte(fmt.Sprintf("different words %d", e.n))); err != nil {
		return worker.Conclusion{}, err
	}
	return worker.Conclusion{}, worker.ErrContinue
}

type pauseReviewer struct{ calls int }

func (r *pauseReviewer) Review(context.Context, core.Graph, string) error {
	r.calls++
	return &core.Pause{Reason: "no evidence despite changing summaries"}
}
func TestChangedCheckpointStillGetsIndependentReview(t *testing.T) {
	b := newBoard(t)
	e := &varyingExecutor{}
	r := &pauseReviewer{}
	s := Scheduler{Board: b, Executor: e, Planner: &scriptPlanner{intents: []core.Intent{{Description: "hard task"}}}, Reviewer: r, Cfg: Config{MaxWorkers: 1}}
	_, err := s.Run(context.Background())
	var pause *core.Pause
	if !errors.As(err, &pause) || e.n != 3 || r.calls != 1 {
		t.Fatalf("err=%v slices=%d reviews=%d", err, e.n, r.calls)
	}
	g, _ := b.Graph(context.Background())
	for _, i := range g.Intents {
		if i.Status == core.IntentClaimed {
			t.Fatal("pause left claimed work")
		}
	}
}

type continuingReviewer struct{ calls int }

func (r *continuingReviewer) Review(context.Context, core.Graph, string) error { r.calls++; return nil }

type completingPlanner struct{ calls int }

func (p *completingPlanner) Plan(context.Context, core.Graph) (planner.Decision, error) {
	p.calls++
	if p.calls == 1 {
		return planner.Decision{Kind: planner.ProposeIntents, Intents: []core.Intent{{Description: "long but useful"}}}, nil
	}
	return planner.Decision{Kind: planner.Complete}, nil
}

type eventuallyDone struct{ n int }

func (e *eventuallyDone) Execute(ctx context.Context, i core.Intent, b core.Board) (worker.Conclusion, error) {
	e.n++
	if e.n == 4 {
		return worker.Conclusion{Text: "verified outcome"}, nil
	}
	b.SetCheckpoint(ctx, "intent:"+i.ID, []byte(fmt.Sprintf("observation %d", e.n)))
	return worker.Conclusion{}, worker.ErrContinue
}
func TestReviewCadenceDoesNotLimitTaskExploration(t *testing.T) {
	b := newBoard(t)
	e := &eventuallyDone{}
	r := &continuingReviewer{}
	s := Scheduler{Board: b, Executor: e, Planner: &completingPlanner{}, Reviewer: r, Cfg: Config{MaxWorkers: 1}}
	_, err := s.Run(context.Background())
	if err != nil || e.n != 4 || r.calls != 1 {
		t.Fatalf("review became a task cap: %v slices=%d reviews=%d", err, e.n, r.calls)
	}
}
