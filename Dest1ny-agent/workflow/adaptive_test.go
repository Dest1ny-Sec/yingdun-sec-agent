package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/destiny/destiny-agent/core"
	"os"
	"path/filepath"
	"testing"
)

type adaptiveProvider func(context.Context, string, string, string) (string, error)

func (f adaptiveProvider) Complete(c context.Context, p, s, u string) (string, error) {
	return f(c, p, s, u)
}
func TestIndependentReviewRejectsRewordedProgressAndCanPause(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	b, err := core.OpenBoard(filepath.Join(dir, "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	a := Agent{Board: b, Root: dir, Provider: adaptiveProvider(func(_ context.Context, phase, _, _ string) (string, error) {
		if phase != "progress_review" {
			t.Fatal(phase)
		}
		return `{"continue":true,"reason":"new hypothesis to test","next_hypothesis":"check prerequisite"}`, nil
	})}
	g, _ := b.Graph(ctx)
	if err = a.Review(ctx, g, "first review"); err != nil {
		t.Fatal(err)
	}
	g, _ = b.Graph(ctx)
	err = a.Review(ctx, g, "same route without evidence")
	var pause *core.Pause
	if !errors.As(err, &pause) {
		t.Fatalf("expected pause, got %v", err)
	}
}
func TestReviewCannotCiteInventedEvidence(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	b, err := core.OpenBoard(filepath.Join(dir, "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	a := Agent{Board: b, Root: dir, Provider: adaptiveProvider(func(context.Context, string, string, string) (string, error) {
		return `{"continue":true,"reason":"claim progress","evidence_ids":["invented"]}`, nil
	})}
	g, _ := b.Graph(ctx)
	if err = a.Review(ctx, g, "review"); err == nil {
		t.Fatal("invented evidence accepted")
	}
}
func TestResumeCarriesHistoryAndAnswersButNotClaims(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	old, err := core.OpenBoard(filepath.Join(dir, "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	old.CreateFact(ctx, core.Fact{Source: "intent:old", Description: "old environment observation"})
	old.CreateIntent(ctx, core.Intent{Description: "failed approach", ID: "old-intent"})
	old.SetCheckpoint(ctx, "bench-answer:hash", []byte("true"))
	old.SetCheckpoint(ctx, "intent:old-intent", []byte(`{"checkpoint":"specific result and untested next step"}`))
	old.SetCheckpoint(ctx, "adaptive_review", []byte(`{"reason":"no credible route"}`))
	data, err := (&Agent{Board: old}).ExportResume(ctx)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "resume.json")
	os.WriteFile(path, data, 0600)
	fresh, err := core.OpenBoard(filepath.Join(dir, "new.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if err = (&Agent{Board: fresh}).RestoreResume(ctx, path); err != nil {
		t.Fatal(err)
	}
	g, _ := fresh.Graph(ctx)
	if len(g.Intents) != 0 || len(g.Facts) < 3 {
		t.Fatalf("bad resumed graph %+v", g)
	}
	cp, err := fresh.GetCheckpoint(ctx, "bench-answer:hash")
	if err != nil || string(cp.Payload) != "true" {
		t.Fatalf("answer journal lost %v", err)
	}
	if _, err = fresh.GetCheckpoint(ctx, "task"); !errors.Is(err, core.ErrNotFound) {
		t.Fatal("old task identity restored")
	}
	var encoded core.Graph
	if err = json.Unmarshal(data, &encoded); err != nil {
		t.Fatal(err)
	}
}

func TestReviewCannotTreatMissingDecisionAsPause(t *testing.T) {
	dir := t.TempDir()
	b, err := core.OpenBoard(filepath.Join(dir, "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	a := Agent{Board: b, Root: dir, Provider: adaptiveProvider(func(context.Context, string, string, string) (string, error) {
		return `{"reason":"incomplete model response"}`, nil
	})}
	g, _ := b.Graph(context.Background())
	err = a.Review(context.Background(), g, "review")
	var pause *core.Pause
	if err == nil || errors.As(err, &pause) {
		t.Fatalf("missing decision became a scheduling pause: %v", err)
	}
}
