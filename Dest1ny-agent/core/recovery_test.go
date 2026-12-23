package core

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestStateLockPreventsConcurrentExecution(t *testing.T) {
	started := make(chan struct{})
	resume := make(chan struct{})
	finished := make(chan error, 1)
	a := &fakeAgent{fn: func(p string, _ Request) (Outcome, error) {
		if p == "execute" {
			close(started)
			<-resume
			return Outcome{}, errors.New("stop")
		}
		panic(p)
	}}
	e := Engine{Agent: a, StatePath: filepath.Join(t.TempDir(), "state.json")}
	go func() { _, err := e.Run(context.Background(), taskFixture()); finished <- err }()
	<-started
	other := Engine{Agent: &fakeAgent{fn: func(string, Request) (Outcome, error) {
		t.Error("second agent ran")
		return Outcome{}, errors.New("bad")
	}}, StatePath: e.StatePath}
	if _, err := other.Run(context.Background(), taskFixture()); err == nil {
		t.Error("concurrent engine accepted")
	}
	close(resume)
	<-finished
	// Lock must release on errors.
	unlock, err := acquireLock(e.StatePath + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}
func TestRecoverClaimAndRejectDuplicateConclusion(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	id, err := b.CreateIntent(ctx, Intent{Description: "step"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Claim(ctx, id, "old"); err != nil {
		t.Fatal(err)
	}
	if err := b.RecoverClaims(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.Claim(ctx, id, "new"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Conclude(ctx, id, "new", "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Conclude(ctx, id, "new", "duplicate"); err == nil {
		t.Fatal("duplicate conclusion accepted")
	}
	if err := b.Release(ctx, id, "new"); err == nil {
		t.Fatal("terminal intent reopened")
	}
}
