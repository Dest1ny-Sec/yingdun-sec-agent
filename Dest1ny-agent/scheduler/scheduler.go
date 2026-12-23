// Package scheduler drives the blackboard loop: seed -> plan -> dispatch
// workers -> converge.
//
// It is the Go distillation of yingdun's run_manager.py stigmergy loop, but
// with the SRC-specific topology removed. The essential algorithm kept:
//
//   - seed origin/goal facts once,
//   - ask the planner for the next intents (incremental, so only new facts
//     are re-read),
//   - dispatch a worker per open intent up to a concurrency cap,
//   - if the planner returns nothing new, force a bootstrap intent on an
//     empty board, otherwise converge,
//   - stop on a terminal round cap or cancellation.
//
// The strategy decision (TSecBench) is SERIAL first: the concurrency cap
// defaults to 1; independent runnable steps may be parallelized explicitly. Parallel width is a config
// knob, not the default.
package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/destiny/destiny-agent/supervisor"
	"github.com/destiny/destiny-agent/verifier"
	"log"
	"strings"
	"time"

	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/planner"
	"github.com/destiny/destiny-agent/worker"
)

// Config tunes the loop. Serial-first is the TSecBench default.
type Config struct {
	// MaxWorkers is the concurrency cap. Default 1 (serial-first).
	MaxWorkers int
	// MaxRounds is an optional execution cap. Zero is unlimited; reaching it returns ErrRoundLimit.
	MaxRounds int
	// bootstrapDesc seeds an empty board with an initial reconnaissance
	// intent so a fresh run never converge-seems-done.
	Objective       string
	Inputs          []string
	Constraints     []string
	Acceptance      []string
	WorkDir         string
	ControlInterval time.Duration
	BootstrapDesc   string
}

// Scheduler owns one task's blackboard loop.
type Scheduler struct {
	Board      core.Board
	Planner    planner.Planner
	Executor   worker.Executor
	WorkerName string
	Controller Controller
	Reviewer   Reviewer
	Cfg        Config
}

// Run seeds the board and loops until the planner converges or the round cap
// is hit. It returns the final graph snapshot.
func (s *Scheduler) Run(ctx context.Context) (core.Graph, error) {
	if s.Board == nil || s.Planner == nil || s.Executor == nil {
		return core.Graph{}, errors.New("scheduler: nil board, planner or executor")
	}
	cfg := s.Cfg
	if cfg.MaxWorkers <= 0 {
		cfg.MaxWorkers = 1 // serial-first
	}
	if cfg.MaxRounds < 0 {
		return core.Graph{}, errors.New("negative max rounds")
	}
	name := s.WorkerName
	if name == "" {
		name = "w0"
	}

	if err := s.seed(ctx); err != nil {
		return core.Graph{}, err
	}

	seen := planner.NewIncremental(s.Planner)

	slices := 0
	for round := 0; cfg.MaxRounds == 0 || round < cfg.MaxRounds; round++ {
		if err := ctx.Err(); err != nil {
			return core.Graph{}, err
		}
		if b, ok := s.Board.(interface{ FailDependents(context.Context) error }); ok {
			if err := b.FailDependents(ctx); err != nil {
				return core.Graph{}, err
			}
		}
		g, err := s.Board.Graph(ctx)
		if err != nil {
			return core.Graph{}, err
		}
		for _, it := range g.Intents {
			if it.Status == core.IntentClaimed {
				return g, errors.New("unfinished claim: recover under exclusive run lock before scheduling")
			}
		}
		open, readyErr := readyIntents(ctx, g, cfg.WorkDir)
		if readyErr != nil {
			return g, readyErr
		}

		if s.Reviewer != nil && slices >= 3 {
			if err := s.Reviewer.Review(ctx, g, "三个执行片段结束，检查证据是否增加、是否重复路线；耗时本身不是暂停理由"); err != nil {
				return g, err
			}
			slices = 0
		}

		if len(open) == 0 {
			dec, err := seen.Plan(ctx, g)
			if err != nil {
				return core.Graph{}, err
			}
			switch dec.Kind {
			case planner.ProposeIntents:
				if len(dec.Intents) == 0 {
					return g, errors.New("planner proposed an empty work list")
				}
				for j := range dec.Intents {
					if dec.Intents[j].ID == "" {
						dec.Intents[j].ID = core.NewID()
					}
				}
				if err := core.ValidatePlan(g, dec.Intents); err != nil {
					return g, err
				}
				if b, ok := s.Board.(interface {
					AddPlan(context.Context, []core.Intent) error
				}); ok {
					if err := b.AddPlan(ctx, dec.Intents); err != nil {
						return g, err
					}
				} else {
					for _, it := range dec.Intents {
						if _, err := s.Board.CreateIntent(ctx, it); err != nil {
							return g, err
						}
					}
				}

				g, err = s.Board.Graph(ctx)
				if err != nil {
					return core.Graph{}, err
				}
				open, err = readyIntents(ctx, g, cfg.WorkDir)
				if err != nil {
					return g, err
				}
			case planner.Complete:
				if hasPending(g) {
					return g, ErrDependencies
				}
				return s.Board.Graph(ctx)
			case planner.Noop:
				if s.Reviewer != nil && exploredCount(g) > 0 {
					if err := s.Reviewer.Review(ctx, g, "planner没有新方向；独立检查遗漏，若无可验证的新假设则暂存"); err != nil {
						return g, err
					}
					seen = planner.NewIncremental(s.Planner)
					continue
				}
				// Guard against premature convergence on an empty board
				// (yingdun _reason_once's forced bootstrap).
				if exploredCount(g) == 0 && cfg.BootstrapDesc != "" {
					log.Printf("scheduler: noop on empty board — forcing bootstrap")
					it := planner.BootstrapIntent(cfg.BootstrapDesc)
					if _, err := s.Board.CreateIntent(ctx, it); err != nil {
						return core.Graph{}, err
					}
					g, err = s.Board.Graph(ctx)
					if err != nil {
						return core.Graph{}, err
					}
					open, err = readyIntents(ctx, g, cfg.WorkDir)
					if err != nil {
						return g, err
					}
				} else {
					// Never converge with unresolved dependency-blocked steps.
					if hasPending(g) {
						return g, ErrDependencies
					}
					// No new work on a non-empty board: converge.
					return s.Board.Graph(ctx)
				}
			}
		}

		if len(open) == 0 {
			if hasPending(g) {
				return g, ErrDependencies
			}
			return s.Board.Graph(ctx)
		}

		slices++
		if err := s.dispatch(ctx, open, cfg.MaxWorkers, name); err != nil {
			return core.Graph{}, err
		}
	}

	g, err := s.Board.Graph(ctx)
	if err != nil {
		return core.Graph{}, err
	}
	return g, ErrRoundLimit
}

var ErrRoundLimit = errors.New("planning round limit reached before convergence")

// dispatch runs workers over open intents up to the concurrency cap. Serial
// (cap 1) blocks until the single worker finishes; higher caps run them in
// parallel and wait for all.
func (s *Scheduler) dispatch(ctx context.Context, open []core.Intent, maxWorkers int, name string) error {
	if len(open) > maxWorkers {
		open = open[:maxWorkers]
	}
	child, cancelAll := context.WithCancel(ctx)
	defer cancelAll()
	type result struct {
		id  string
		err error
	}
	results := make(chan result, len(open))
	active := map[string]context.CancelFunc{}
	cancelled := map[string]bool{}
	for i, it := range open {
		run, cancel := context.WithCancel(child)
		active[it.ID] = cancel
		go func(it core.Intent, i int) {
			w := worker.Worker{Board: s.Board, Executor: s.Executor, Name: fmt.Sprintf("%s%d", name, i), WorkDir: s.Cfg.WorkDir}
			_, err := w.Work(run, it)
			results <- result{it.ID, err}
		}(it, i)
	}
	interval := s.Cfg.ControlInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	type controlResult struct {
		controls []Control
		err      error
	}
	controls := make(chan controlResult, 1)
	controlling := false
	controlCtx, stopControl := context.WithCancel(child)
	defer stopControl()
	requestControl := func() {
		if s.Controller == nil || controlling || len(active) == 0 {
			return
		}
		g, err := s.Board.Graph(child)
		if err != nil {
			return
		}
		ids := []string{}
		for id := range active {
			ids = append(ids, id)
		}
		controlling = true
		go func() { c, err := s.Controller.Control(controlCtx, g, ids); controls <- controlResult{c, err} }()
	}
	var first error
	for len(active) > 0 {
		select {
		case r := <-results:
			active[r.id]()
			delete(active, r.id)
			if errors.Is(r.err, worker.ErrContinue) {
				if err := s.trackProgress(ctx, r.id); err != nil {
					if first == nil {
						first = err
					}
					cancelAll()
				}
			}
			if errors.Is(r.err, core.ErrActionUncertain) || errors.Is(r.err, supervisor.ErrUnresponsive) {
				if first == nil {
					first = r.err
				}
				cancelAll()
			} else if cancelled[r.id] || errors.Is(r.err, core.ErrControlCancelled) {
				if b, ok := s.Board.(interface {
					CancelOpen(context.Context, string) error
				}); ok {
					_ = b.CancelOpen(ctx, r.id)
				}
			} else if r.err != nil && !errors.Is(r.err, worker.ErrContinue) {
				if first == nil {
					first = r.err
				}
				cancelAll()
			}
			requestControl()
		case <-tick.C:
			requestControl()
		case c := <-controls:
			controlling = false
			if c.err != nil {
				continue
			}
			for _, m := range c.controls {
				_, ok := active[m.IntentID]
				if !ok {
					continue
				}
				if m.Kind != "nudge" && m.Kind != "cancel" {
					continue
				}
				if b, ok := s.Board.(interface {
					Send(context.Context, string, string, string) error
				}); ok {
					if err := b.Send(ctx, m.IntentID, m.Kind, m.Message); err != nil {
						if errors.Is(err, core.ErrNotFound) {
							continue
						}
						if first == nil {
							first = err
						}
						cancelAll()
						continue
					}
				}
				if m.Kind == "cancel" {
					cancelled[m.IntentID] = true
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return first

}

// seed writes origin/goal facts once (idempotent by source).
func (s *Scheduler) seed(ctx context.Context) error {
	g, err := s.Board.Graph(ctx)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, f := range g.Facts {
		have[f.Source] = true
	}
	if !have["origin"] {
		if _, err := s.Board.CreateFact(ctx, core.Fact{Source: "origin", Description: strings.Join(s.Cfg.Inputs, "\n"), Kind: "info"}); err != nil {
			return err
		}
	}
	if !have["goal"] {
		if _, err := s.Board.CreateFact(ctx, core.Fact{Source: "goal", Description: s.Cfg.Objective + "\nConstraints: " + strings.Join(s.Cfg.Constraints, "; ") + "\nAcceptance: " + strings.Join(s.Cfg.Acceptance, "; "), Kind: "info"}); err != nil {
			return err
		}
	}
	return nil
}

func openIntents(g core.Graph) []core.Intent {
	out := make([]core.Intent, 0)
	for _, it := range g.Intents {
		if it.Status == core.IntentOpen {
			out = append(out, it)
		}
	}
	return out
}

func exploredCount(g core.Graph) int {
	n := 0
	for _, f := range g.Facts {
		if f.Source != "origin" && f.Source != "goal" {
			n++
		}
	}
	for _, it := range g.Intents {
		if it.Status == core.IntentConcluded || it.Status == core.IntentFailed {
			n++
		}
	}
	return n
}

var ErrDependencies = errors.New("unresolved prerequisites: task is not complete")

type Control struct {
	IntentID string `json:"intent_id"`
	Kind     string `json:"kind"`
	Message  string `json:"message"`
}
type Controller interface {
	Control(context.Context, core.Graph, []string) ([]Control, error)
}

func hasPending(g core.Graph) bool {
	for _, i := range g.Intents {
		if i.Status == core.IntentOpen || i.Status == core.IntentClaimed {
			return true
		}
	}
	return false
}
func readyIntents(ctx context.Context, g core.Graph, root string) ([]core.Intent, error) {
	statuses := map[string]string{}
	facts := map[string]bool{}
	for _, i := range g.Intents {
		statuses[i.ID] = i.Status
	}
	for _, f := range g.Facts {
		facts[f.ID] = true
	}
	out := []core.Intent{}
	for _, i := range openIntents(g) {
		ready := true
		for _, id := range i.DependsOn {
			if statuses[id] != core.IntentConcluded {
				ready = false
			}
		}
		for _, id := range i.FromFacts {
			if !facts[id] {
				ready = false
			}
		}
		if !ready {
			continue
		}
		if len(i.Requires) > 0 {
			v, err := (verifier.Mechanical{}).Validate(ctx, verifier.AcceptanceTask{Root: root, Acceptance: i.Requires})
			if err != nil {
				return nil, err
			}
			if !v.Accepted {
				continue
			}
		}
		out = append(out, i)
	}
	return out, nil
}

// Repeated identical checkpoints trigger a strategy change, not task completion.
func (s *Scheduler) trackProgress(ctx context.Context, id string) error {
	var tracker struct {
		Digest  string
		Repeats int
	}
	cp, err := s.Board.GetCheckpoint(ctx, "intent:"+id)
	if err != nil && !errors.Is(err, core.ErrNotFound) {
		return err
	}
	old, err := s.Board.GetCheckpoint(ctx, "progress:"+id)
	if err == nil {
		if err := json.Unmarshal(old.Payload, &tracker); err != nil {
			return err
		}
	} else if !errors.Is(err, core.ErrNotFound) {
		return err
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(cp.Payload))
	if hash == tracker.Digest {
		tracker.Repeats++
	} else {
		tracker.Digest = hash
		tracker.Repeats = 1
	}
	data, _ := json.Marshal(tracker)
	if err := s.Board.SetCheckpoint(ctx, "progress:"+id, data); err != nil {
		return err
	}
	if tracker.Repeats < 3 {
		return nil
	}
	if err := s.Board.Claim(ctx, id, "diagnostic"); err != nil {
		if errors.Is(err, core.ErrIntentClaimed) {
			return nil
		}
		return err
	}
	if err := s.Board.Fail(ctx, id, "diagnostic"); err != nil {
		return err
	}
	_, err = s.Board.CreateFact(ctx, core.Fact{Source: "diagnostic", Kind: "progress", Description: "Step " + id + " returned the same persisted checkpoint three times. This method is stalled; plan a different method or resolve the missing condition. Task is NOT complete."})
	return err
}
