package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type fakeAgent struct {
	calls []string
	fn    func(string, Request) (Outcome, error)
}

func (a *fakeAgent) Run(_ context.Context, p string, r Request) (Outcome, error) {
	a.calls = append(a.calls, p)
	return a.fn(p, r)
}

func taskFixture() Task {
	return Task{Objective: "create artifact", Acceptance: []string{"verified"}, Submission: "save to destination"}
}

func TestRejectThenCorrectAndSubmit(t *testing.T) {
	verifies := 0
	a := &fakeAgent{fn: func(p string, r Request) (Outcome, error) {
		switch p {
		case "execute":
			return Outcome{Status: "ready", Result: "artifact"}, nil
		case "verify":
			verifies++
			if verifies == 1 {
				return Outcome{Status: "rejected", Feedback: "fix"}, nil
			}
			return Outcome{Status: "accepted"}, nil
		case "submit":
			return Outcome{Status: "submitted", Receipt: "confirmed"}, nil
		}
		panic(p)
	}}
	e := Engine{Agent: a, StatePath: filepath.Join(t.TempDir(), "state.json")}
	s, err := e.Run(context.Background(), taskFixture())
	if err != nil || s.Phase != "done" || verifies != 2 {
		t.Fatalf("%+v %v", s, err)
	}
	// A completed task must not execute again on a second Run.
	calls := len(a.calls)
	if _, err = e.Run(context.Background(), taskFixture()); err != nil || len(a.calls) != calls {
		t.Fatal("completed task executed again", err)
	}
}

func TestInterruptedSubmissionReconciles(t *testing.T) {
	a := &fakeAgent{fn: func(p string, r Request) (Outcome, error) {
		switch p {
		case "execute":
			return Outcome{Status: "ready", Result: "artifact"}, nil
		case "verify":
			return Outcome{Status: "accepted"}, nil
		case "submit":
			return Outcome{}, errors.New("connection lost")
		}
		panic(p)
	}}
	e := Engine{Agent: a, StatePath: filepath.Join(t.TempDir(), "state.json")}
	if _, err := e.Run(context.Background(), taskFixture()); err == nil {
		t.Fatal("expected failure")
	}
	// On resume, the engine must reconcile instead of re-submitting blindly.
	a.fn = func(p string, r Request) (Outcome, error) {
		if p != "reconcile" {
			t.Fatalf("unsafe replay: %s", p)
		}
		return Outcome{Status: "submitted", Receipt: "remote receipt"}, nil
	}
	if s, err := e.Run(context.Background(), taskFixture()); err != nil || s.Phase != "done" {
		t.Fatal(s, err)
	}
}

func TestTaskMismatchRejected(t *testing.T) {
	e := Engine{Agent: &fakeAgent{}, StatePath: filepath.Join(t.TempDir(), "state.json")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = e.Run(ctx, taskFixture())
	changed := taskFixture()
	changed.Objective = "another task"
	if _, err := e.Run(ctx, changed); err == nil {
		t.Fatal("task mismatch accepted")
	}
}
func TestSubmissionActionMatchesRequestAndDurableMarker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	a := &fakeAgent{fn: func(phase string, r Request) (Outcome, error) {
		if phase != r.State.Phase {
			t.Fatalf("action/request mismatch: %s vs %s", phase, r.State.Phase)
		}
		switch phase {
		case "execute":
			return Outcome{Status: "ready", Result: "artifact"}, nil
		case "verify":
			return Outcome{Status: "accepted"}, nil
		case "submit":
			var disk State
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &disk); err != nil {
				t.Fatal(err)
			}
			if disk.Phase != "submit" || !disk.SubmissionStarted {
				t.Fatalf("submission uncertainty was not persisted before I/O: %+v", disk)
			}
			return Outcome{}, errors.New("simulated crash before external I/O")
		}
		panic(phase)
	}}
	engine := Engine{Agent: a, StatePath: path}
	if _, err := engine.Run(context.Background(), taskFixture()); err == nil {
		t.Fatal("expected interruption")
	}
	a.fn = func(phase string, r Request) (Outcome, error) {
		if phase != "reconcile" || r.State.Phase != phase {
			t.Fatal("did not select recovery action", phase, r.State)
		}
		return Outcome{Status: "submitted", Receipt: "verified"}, nil
	}
	state, err := engine.Run(context.Background(), taskFixture())
	if err != nil || state.Phase != "done" || state.SubmissionStarted {
		t.Fatal(state, err)
	}
}

func TestPlatformRevisionReturnsToExecution(t *testing.T) {
	executions, submissions := 0, 0
	a := &fakeAgent{fn: func(phase string, r Request) (Outcome, error) {
		switch phase {
		case "execute":
			executions++
			if executions == 2 && (r.State.Feedback != "missing answer" || r.State.SubmissionStarted) {
				t.Fatal("revision lost feedback or retained submission marker")
			}
			return Outcome{Status: "ready", Result: "candidate"}, nil
		case "verify":
			return Outcome{Status: "accepted"}, nil
		case "submit":
			submissions++
			if submissions == 1 {
				return Outcome{Status: "revise", Feedback: "missing answer"}, nil
			}
			return Outcome{Status: "submitted", Receipt: "confirmed"}, nil
		}
		t.Fatalf("unexpected phase %s", phase)
		return Outcome{}, nil
	}}
	state, err := (&Engine{Agent: a, StatePath: filepath.Join(t.TempDir(), "state.json")}).Run(context.Background(), taskFixture())
	if err != nil || state.Phase != "done" || executions != 2 || submissions != 2 {
		t.Fatalf("%+v %v executions=%d submissions=%d", state, err, executions, submissions)
	}
}
