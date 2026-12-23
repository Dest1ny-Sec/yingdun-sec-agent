package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/planner"
	"github.com/destiny/destiny-agent/worker"
)

// --- scripted planner ------------------------------------------------

// scriptPlanner proposes a fixed list of intents on first call, then noops.
type scriptPlanner struct {
	intents []core.Intent
	called  int
}

func (p *scriptPlanner) Plan(_ context.Context, _ core.Graph) (planner.Decision, error) {
	p.called++
	if p.called == 1 && len(p.intents) > 0 {
		return planner.Decision{Kind: planner.ProposeIntents, Intents: p.intents}, nil
	}
	return planner.Decision{Kind: planner.Noop}, nil
}

// alwaysNoopPlanner always returns Noop, used to exercise the empty-board
// bootstrap path (yingdun's forced recon on an empty board).
type alwaysNoopPlanner struct{}

func (alwaysNoopPlanner) Plan(_ context.Context, _ core.Graph) (planner.Decision, error) {
	return planner.Decision{Kind: planner.Noop}, nil
}

// --- scripted executor ------------------------------------------------

// scriptExecutor concludes every intent with a fixed fact.
type scriptExecutor struct{}

func (scriptExecutor) Execute(_ context.Context, _ core.Intent, _ core.Board) (worker.Conclusion, error) {
	return worker.Conclusion{Text: "confirmed step"}, nil
}

// deadEndExecutor fails every intent (all dead ends).
type deadEndExecutor struct{}

func (deadEndExecutor) Execute(_ context.Context, _ core.Intent, _ core.Board) (worker.Conclusion, error) {
	return worker.Conclusion{DeadEnd: true}, nil
}

// --- helpers ----------------------------------------------------------

func newBoard(t *testing.T) *core.SQLiteBoard {
	t.Helper()
	b, err := core.OpenBoard(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestSerialThreeStepTask(t *testing.T) {
	b := newBoard(t)
	sched := &Scheduler{
		Board: b,
		Planner: &scriptPlanner{intents: []core.Intent{
			{Description: "step 1", Creator: "reason"},
			{Description: "step 2", Creator: "reason"},
			{Description: "step 3", Creator: "reason"},
		}},
		Executor: scriptExecutor{},
		Cfg:      Config{MaxWorkers: 1, MaxRounds: 8, BootstrapDesc: "initial recon"},
	}
	ctx := context.Background()
	g, err := sched.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// All three intents must be concluded, each producing a fact.
	intents := g.Intents
	concluded := 0
	for _, it := range intents {
		if it.Status == core.IntentConcluded {
			concluded++
			if it.ToFactID == "" {
				t.Fatalf("concluded intent %s has no fact", it.ID)
			}
		}
	}
	if concluded != 3 {
		t.Fatalf("concluded %d intents, want 3", concluded)
	}
	// origin + goal + 3 concluded facts = 5 facts total.
	if len(g.Facts) != 5 {
		t.Fatalf("facts = %d, want 5", len(g.Facts))
	}
}

func TestBootstrapOnEmptyBoard(t *testing.T) {
	b := newBoard(t)
	// Planner always noops — empty board must be bootstrap-seeded, not converge.
	sched := &Scheduler{
		Board:    b,
		Planner:  alwaysNoopPlanner{},
		Executor: scriptExecutor{},
		Cfg:      Config{MaxWorkers: 1, MaxRounds: 4, BootstrapDesc: "initial recon"},
	}
	g, err := sched.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The bootstrap intent must exist and have been concluded.
	foundBootstrap := false
	for _, it := range g.Intents {
		if it.Creator == "bootstrap" && it.Status == core.IntentConcluded {
			foundBootstrap = true
		}
	}
	if !foundBootstrap {
		t.Fatalf("expected a concluded bootstrap intent, got %+v", g.Intents)
	}
}

func TestConvergeOnNoopAfterWork(t *testing.T) {
	b := newBoard(t)
	sched := &Scheduler{
		Board:    b,
		Planner:  &scriptPlanner{intents: []core.Intent{{Description: "step", Creator: "reason"}}},
		Executor: scriptExecutor{},
		Cfg:      Config{MaxWorkers: 1, MaxRounds: 8, BootstrapDesc: ""},
	}
	g, err := sched.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// After the single intent concludes, the planner noops and (non-empty
	// board) the scheduler converges: exactly 1 concluded intent.
	if len(g.Intents) != 1 || g.Intents[0].Status != core.IntentConcluded {
		t.Fatalf("unexpected convergence: %+v", g.Intents)
	}
}

func TestDeadEndIntentsFail(t *testing.T) {
	b := newBoard(t)
	sched := &Scheduler{
		Board:    b,
		Planner:  &scriptPlanner{intents: []core.Intent{{Description: "dead", Creator: "reason"}}},
		Executor: deadEndExecutor{},
		Cfg:      Config{MaxWorkers: 1, MaxRounds: 8, BootstrapDesc: "initial recon"},
	}
	g, err := sched.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The intent must be failed (not concluded), and no fact written for it.
	if len(g.Intents) != 1 || g.Intents[0].Status != core.IntentFailed {
		t.Fatalf("intent status = %v", g.Intents)
	}
	// Only origin + goal facts (dead end writes nothing).
	if len(g.Facts) != 2 {
		t.Fatalf("facts = %d, want 2 (dead end must not write a fact)", len(g.Facts))
	}
}

func TestCancellationStopsLoop(t *testing.T) {
	b := newBoard(t)
	sched := &Scheduler{
		Board:    b,
		Planner:  &scriptPlanner{intents: []core.Intent{{Description: "x", Creator: "reason"}}},
		Executor: scriptExecutor{},
		Cfg:      Config{MaxWorkers: 1, MaxRounds: 100, BootstrapDesc: "recon"},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sched.Run(ctx); err == nil {
		t.Fatal("expected cancellation error")
	} else if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

type endlessPlanner struct{ n int }

func (p *endlessPlanner) Plan(context.Context, core.Graph) (planner.Decision, error) {
	p.n++
	return planner.Decision{Kind: planner.ProposeIntents, Intents: []core.Intent{{Description: fmt.Sprint(p.n)}}}, nil
}
func TestRoundExhaustionIsNotSuccess(t *testing.T) {
	s := Scheduler{Board: newBoard(t), Planner: &endlessPlanner{}, Executor: scriptExecutor{}, Cfg: Config{MaxRounds: 1}}
	if _, err := s.Run(context.Background()); !errors.Is(err, ErrRoundLimit) {
		t.Fatalf("expected round limit error, got %v", err)
	}
}

type orderExecutor struct{ order []string }

func (e *orderExecutor) Execute(_ context.Context, it core.Intent, _ core.Board) (worker.Conclusion, error) {
	e.order = append(e.order, it.ID)
	return worker.Conclusion{Text: "done"}, nil
}
func TestDependenciesPreventEarlyDispatch(t *testing.T) {
	b := newBoard(t)
	p := &scriptPlanner{intents: []core.Intent{{ID: "child", Description: "consume", DependsOn: []string{"parent"}}, {ID: "parent", Description: "produce"}}}
	e := &orderExecutor{}
	s := Scheduler{Board: b, Planner: p, Executor: e, Cfg: Config{MaxWorkers: 2, MaxRounds: 6}}
	if _, err := s.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(e.order) != 2 || e.order[0] != "parent" || e.order[1] != "child" {
		t.Fatal(e.order)
	}
}

type nudgeController struct{}

func (nudgeController) Control(_ context.Context, _ core.Graph, active []string) ([]Control, error) {
	out := []Control{}
	for _, id := range active {
		if id == "slow" {
			out = append(out, Control{IntentID: id, Kind: "nudge", Message: "reuse fast result"})
		}
	}
	return out, nil
}

type coordinatedExecutor struct {
	started  chan struct{}
	received chan struct{}
}

func (e coordinatedExecutor) Execute(ctx context.Context, it core.Intent, b core.Board) (worker.Conclusion, error) {
	if it.ID == "fast" {
		select {
		case <-e.started:
		case <-ctx.Done():
			return worker.Conclusion{}, ctx.Err()
		}
		return worker.Conclusion{Text: "fast result"}, nil
	}
	close(e.started)
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return worker.Conclusion{}, ctx.Err()
		case <-timer.C:
			return worker.Conclusion{}, errors.New("runtime nudge never arrived")
		case <-tick.C:
			messages, err := b.(*core.SQLiteBoard).Messages(ctx, it.ID)
			if err != nil {
				return worker.Conclusion{}, err
			}
			for _, m := range messages {
				if m.Body == "reuse fast result" {
					close(e.received)
					_, _ = b.(*core.SQLiteBoard).StageControls(ctx, it.ID)
					_ = b.(*core.SQLiteBoard).ApplyControls(ctx, it.ID, []int64{m.ID})
					return worker.Conclusion{Text: "reused result"}, nil
				}
			}
		}
	}
}
func TestRunningWorkerReceivesNewResultNudge(t *testing.T) {
	b := newBoard(t)
	received := make(chan struct{})
	s := Scheduler{Board: b, Planner: &scriptPlanner{intents: []core.Intent{{ID: "fast", Description: "fast"}, {ID: "slow", Description: "slow"}}}, Executor: coordinatedExecutor{make(chan struct{}), received}, Controller: nudgeController{}, Cfg: Config{MaxWorkers: 2, MaxRounds: 5, ControlInterval: time.Hour}}
	if _, err := s.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-received:
	default:
		t.Fatal("nudge not delivered")
	}
}

type unchangedExecutor struct{}

func (unchangedExecutor) Execute(ctx context.Context, it core.Intent, b core.Board) (worker.Conclusion, error) {
	_ = b.SetCheckpoint(ctx, "intent:"+it.ID, []byte(`{"checkpoint":"same state"}`))
	return worker.Conclusion{}, worker.ErrContinue
}
func TestIdenticalCheckpointsTriggerDiagnosisInsteadOfInfiniteReplay(t *testing.T) {
	b := newBoard(t)
	s := Scheduler{Board: b, Planner: &scriptPlanner{intents: []core.Intent{{ID: "stuck", Description: "try a method"}}}, Executor: unchangedExecutor{}, Cfg: Config{MaxRounds: 8}}
	g, err := s.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Intents) != 1 || g.Intents[0].Status != core.IntentFailed {
		t.Fatal(g.Intents)
	}
	found := false
	for _, f := range g.Facts {
		if f.Source == "diagnostic" {
			found = true
		}
	}
	if !found {
		t.Fatal("no diagnostic for stalled method")
	}
}

type diagnosticCollisionBoard struct{ core.Board }

func (b diagnosticCollisionBoard) Claim(ctx context.Context, id, owner string) error {
	if owner == "diagnostic" {
		return core.ErrIntentClaimed
	}
	return b.Board.Claim(ctx, id, owner)
}
func TestDiagnosticClaimCollisionIsNotFatal(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	_, _ = b.CreateIntent(ctx, core.Intent{ID: "i", Description: "step"})
	_ = b.SetCheckpoint(ctx, "intent:i", []byte("unchanged"))
	s := Scheduler{Board: diagnosticCollisionBoard{b}}
	for n := 0; n < 3; n++ {
		if err := s.trackProgress(ctx, "i"); err != nil {
			t.Fatal("benign diagnostic contention cancelled work", err)
		}
	}
	it, err := b.GetIntent(ctx, "i")
	if err != nil || it.Status != core.IntentOpen {
		t.Fatal(it, err)
	}
}
