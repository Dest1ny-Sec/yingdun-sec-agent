package core

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestControlsSurviveStagingUntilExplicitApplication(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	_, err := b.CreateIntent(ctx, Intent{ID: "i", Description: "step"})
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 8; n++ {
		if err := b.Send(ctx, "i", "nudge", string(rune('a'+n))); err != nil {
			t.Fatal(err)
		}
	}
	messages, err := b.StageControls(ctx, "i")
	if err != nil || len(messages) != 8 {
		t.Fatal(messages, err)
	}
	pending, err := b.UnappliedControls(ctx, "i")
	if err != nil || len(pending) != 8 {
		t.Fatal("staging was incorrectly treated as application", pending, err)
	}
	ids := []int64{}
	for _, m := range messages {
		ids = append(ids, m.ID)
	}
	if err := b.ApplyControls(ctx, "other", ids); err == nil {
		t.Fatal("cross-intent acknowledgement accepted")
	}
	if err := b.ApplyControls(ctx, "i", ids); err != nil {
		t.Fatal(err)
	}
	pending, err = b.UnappliedControls(ctx, "i")
	if err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
}
func TestConcludeAndLateMessageHaveSafeOrdering(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	_, _ = b.CreateIntent(ctx, Intent{ID: "i", Description: "step"})
	_ = b.Claim(ctx, "i", "w")
	if err := b.Send(ctx, "i", "nudge", "arrived just before completion"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Conclude(ctx, "i", "w", "done"); !errors.Is(err, ErrControlsPending) {
		t.Fatal("unapplied instruction bypassed completion fence", err)
	}
	messages, _ := b.StageControls(ctx, "i")
	if err := b.ApplyControls(ctx, "i", []int64{messages[0].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Conclude(ctx, "i", "w", "done"); err != nil {
		t.Fatal(err)
	}
	if err := b.Send(ctx, "i", "nudge", "too late"); !errors.Is(err, ErrNotFound) {
		t.Fatal("instruction queued after completion", err)
	}
}
func TestFailedStagingRollsBackTheEntireDeliveryBatch(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	_, _ = b.CreateIntent(ctx, Intent{ID: "i", Description: "step"})
	_ = b.Send(ctx, "i", "nudge", "one")
	_ = b.Send(ctx, "i", "nudge", "two")
	messages, _ := b.Messages(ctx, "i")
	trigger := fmt.Sprintf(`CREATE TRIGGER fail_control BEFORE INSERT ON checkpoints WHEN NEW.phase='control:i:%d' BEGIN SELECT RAISE(ABORT,'injected failure');END`, messages[1].ID)
	if _, err := b.db.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	if _, err := b.StageControls(ctx, "i"); err == nil {
		t.Fatal("expected staging error")
	}
	stillQueued, err := b.Messages(ctx, "i")
	if err != nil || len(stillQueued) != 2 {
		t.Fatal("partial staging escaped rollback", stillQueued, err)
	}
	graph, err := b.Graph(ctx)
	if err != nil || len(graph.Checkpoints) != 0 {
		t.Fatal("partial checkpoint escaped rollback", graph, err)
	}
}
