package planner

import (
	"context"
	"errors"
	"testing"

	"github.com/destiny/destiny-agent/core"
)

// recordingPlanner captures the graph it was handed, returning a fixed
// decision.
type recordingPlanner struct {
	decision Decision
	last     core.Graph
}

func (r *recordingPlanner) Plan(_ context.Context, g core.Graph) (Decision, error) {
	r.last = g
	return r.decision, nil
}

func TestIncrementalPreservesContextAndMarksNewFacts(t *testing.T) {
	base := &recordingPlanner{decision: Decision{Kind: Noop}}
	inc := NewIncremental(base)
	ctx := context.Background()

	f1 := core.Fact{ID: "f1", Description: "first"}
	f2 := core.Fact{ID: "f2", Description: "second"}

	// First turn: both facts are new.
	if _, err := inc.Plan(ctx, core.Graph{Facts: []core.Fact{f1, f2}}); err != nil {
		t.Fatal(err)
	}
	if len(base.last.Facts) != 2 {
		t.Fatalf("first turn saw %d facts, want 2", len(base.last.Facts))
	}

	// Second turn retains all facts and highlights only f3 as new.
	f3 := core.Fact{ID: "f3", Description: "third"}
	if _, err := inc.Plan(ctx, core.Graph{Facts: []core.Fact{f1, f2, f3}}); err != nil {
		t.Fatal(err)
	}
	if len(base.last.Facts) != 3 || len(base.last.NewFacts) != 1 || base.last.NewFacts[0].ID != "f3" {
		t.Fatalf("second turn saw %+v, want only f3", base.last.Facts)
	}

	// Third turn has no delta, but still retains durable context.
	if _, err := inc.Plan(ctx, core.Graph{Facts: []core.Fact{f1, f2, f3}}); err != nil {
		t.Fatal(err)
	}
	if len(base.last.Facts) != 3 || len(base.last.NewFacts) != 0 {
		t.Fatalf("third turn saw %+v, want 0 (no new facts)", base.last.Facts)
	}
}

func TestBootstrapIntent(t *testing.T) {
	it := BootstrapIntent("recon the target")
	if it.Creator != "bootstrap" || it.Description != "recon the target" {
		t.Fatalf("bootstrap intent = %+v", it)
	}
}

type failOncePlanner struct {
	calls int
	last  core.Graph
}

func (p *failOncePlanner) Plan(_ context.Context, g core.Graph) (Decision, error) {
	p.calls++
	p.last = g
	if p.calls == 1 {
		return Decision{}, errors.New("temporary model failure")
	}
	return Decision{Kind: Noop}, nil
}
func TestFailedPlanningDoesNotConsumeNewFacts(t *testing.T) {
	p := &failOncePlanner{}
	inc := NewIncremental(p)
	g := core.Graph{Facts: []core.Fact{{ID: "goal", Description: "target"}}}
	if _, err := inc.Plan(context.Background(), g); err == nil {
		t.Fatal("expected model error")
	}
	if _, err := inc.Plan(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	if len(p.last.Facts) != 1 || len(p.last.NewFacts) != 1 {
		t.Fatal("failed plan consumed facts", p.last)
	}
}
