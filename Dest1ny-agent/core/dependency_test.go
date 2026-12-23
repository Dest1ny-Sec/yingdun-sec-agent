package core

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestClaimEnforcesDependenciesAndFacts(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	if err := b.AddPlan(ctx, []Intent{{ID: "parent", Description: "produce"}, {ID: "child", Description: "consume", DependsOn: []string{"parent"}}}); err != nil {
		t.Fatal(err)
	}
	if err := b.Claim(ctx, "child", "w"); !errors.Is(err, ErrIntentClaimed) {
		t.Fatal("dependency bypass", err)
	}
	if err := b.Claim(ctx, "parent", "w"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Conclude(ctx, "parent", "w", "produced"); err != nil {
		t.Fatal(err)
	}
	if err := b.Claim(ctx, "child", "w"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.CreateIntent(ctx, Intent{ID: "missing", Description: "unknown fact", FromFacts: []string{"not-there"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.Claim(ctx, "missing", "w"); !errors.Is(err, ErrIntentClaimed) {
		t.Fatal("missing fact bypass", err)
	}
}
func TestPlanRejectsCyclesAndLeavesNoPartialGraph(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	if err := b.AddPlan(ctx, []Intent{{ID: "a", DependsOn: []string{"b"}}, {ID: "b", DependsOn: []string{"a"}}}); err == nil {
		t.Fatal("cycle accepted")
	}
	if err := b.AddPlan(ctx, []Intent{{ID: "a"}, {ID: "b", DependsOn: []string{"missing"}}}); err == nil {
		t.Fatal("missing dependency accepted")
	}
	g, err := b.Graph(ctx)
	if err != nil || len(g.Intents) != 0 {
		t.Fatal("partial plan persisted", g, err)
	}
}
func TestPendingActionMustBeReconciledBeforeRecovery(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	if err := b.Record(ctx, "tool_started", "i1", "write:Bash:hash"); err != nil {
		t.Fatal(err)
	}
	pending, err := b.PendingActions(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatal(pending, err)
	}
	if err := b.ResolveAction(ctx, "i1", "write:Bash:hash"); err != nil {
		t.Fatal(err)
	}
	pending, err = b.PendingActions(ctx)
	if err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
}
func TestLegacyNullFactsMigrateWithoutStrandingWork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	b, err := OpenBoard(path)
	if err != nil {
		t.Fatal(err)
	}
	id, err := b.CreateIntent(context.Background(), Intent{Description: "legacy"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.db.Exec(`UPDATE intents SET from_facts='null' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	b.Close()
	b, err = OpenBoard(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Claim(context.Background(), id, "new"); err != nil {
		t.Fatal(err)
	}
}
