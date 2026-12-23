// Package planner turns the blackboard into the next exploration intent.
//
// It is the Go distillation of yingdun's reason.py: INCREMENTAL planning —
// the planner only re-reads facts it has not seen since its last turn, and a
// fresh run is bootstrap-seeded with an initial reconnaissance intent so an
// empty board never converge-seems-done.
//
// The SRC-specific judgement ("depth over breadth", "chain combination",
// vulnerability scoring) is deliberately NOT here — those live in the
// benchmark's own prompt and are injected by the caller. This package owns
// only the generic algorithm: what changed, what's open, what's next.
package planner

import (
	"context"

	"github.com/destiny/destiny-agent/core"
)

// DecisionKind is the planner's one-word answer for a turn.
type DecisionKind string

const (
	// ProposeIntents means new intents were created and should be dispatched.
	ProposeIntents DecisionKind = "intents"
	// Noop means no useful new work; the scheduler decides convergence.
	Noop DecisionKind = "noop"
	// Complete means the objective is met; the scheduler wraps up.
	Complete DecisionKind = "complete"
)

// Decision is the planner's structured output for one turn.
type Decision struct {
	Kind    DecisionKind
	Intents []core.Intent // set when Kind == ProposeIntents
	Summary string        // set when Kind == Complete
}

// Planner decides the next move from a board snapshot. Implementations are
// the seam where a live LLM (with the benchmark's planning prompt) plugs in;
// a scripted planner keeps the scheduler testable without a model.
type Planner interface {
	Plan(context.Context, core.Graph) (Decision, error)
}

// Incremental retains full context and highlights newly observed facts.
type Incremental struct {
	Base    Planner
	seenIDs map[string]bool
}

func NewIncremental(base Planner) *Incremental {
	return &Incremental{Base: base, seenIDs: make(map[string]bool)}
}

// Plan commits its seen-fact cursor only after successful planning.
func (p *Incremental) Plan(ctx context.Context, g core.Graph) (Decision, error) {
	unseen := make([]core.Fact, 0)
	for _, f := range g.Facts {
		if !p.seenIDs[f.ID] {
			unseen = append(unseen, f)
		}
	}
	g.NewFacts = unseen
	decision, err := p.Base.Plan(ctx, g)
	if err == nil {
		for _, f := range g.Facts {
			p.seenIDs[f.ID] = true
		}
	}
	return decision, err
}

// Bootstrap intent seeds a fresh run so an empty board never yields a Noop
// (yingdun run_manager's _inject_bootstrap_recon): the LLM sometimes judges
// an empty board "done", which would strand a run with no exploration at
// all.
func BootstrapIntent(description string) core.Intent {
	return core.Intent{Description: description, Creator: "bootstrap"}
}
