package core

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

func newBoard(t *testing.T) *SQLiteBoard {
	t.Helper()
	b, err := OpenBoard(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatalf("open board: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestFactAppendOnly(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	id, err := b.CreateFact(ctx, Fact{Description: "observed A", Source: "agent", Kind: "info", Confidence: 0.6})
	if err != nil {
		t.Fatal(err)
	}
	_ = id
	facts, err := b.ListFacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts) != 1 || facts[0].Description != "observed A" {
		t.Fatalf("facts = %+v", facts)
	}
	if facts[0].Confidence != 0.6 {
		t.Fatalf("confidence = %v", facts[0].Confidence)
	}
}

func TestClaimRaceReturnsErrIntentClaimed(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	id, err := b.CreateIntent(ctx, Intent{Description: "explore X", Creator: "reason"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Claim(ctx, id, "w1"); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	// second worker racing the same intent must lose — the CAS.
	if err := b.Claim(ctx, id, "w2"); !errors.Is(err, ErrIntentClaimed) {
		t.Fatalf("second claim = %v, want ErrIntentClaimed", err)
	}
	// confirming the claimed intent is visible to open-intents consumers.
	open, err := b.OpenIntents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].Status != IntentClaimed || open[0].Worker != "w1" {
		t.Fatalf("open intents = %+v", open)
	}
}

func TestConcludeIsAtomic(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	id, err := b.CreateIntent(ctx, Intent{Description: "explore X", Creator: "reason"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Claim(ctx, id, "w1"); err != nil {
		t.Fatal(err)
	}
	f, err := b.Conclude(ctx, id, "w1", "found N")
	if err != nil {
		t.Fatal(err)
	}
	if f == nil || f.Source != "intent:"+id {
		t.Fatalf("concluded fact = %+v", f)
	}
	// The intent must now be concluded AND point at the fact.
	got, err := b.GetIntent(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != IntentConcluded || got.ToFactID != f.ID {
		t.Fatalf("intent after conclude = %+v", got)
	}
	// The fact must actually exist (atomicity: never a dangling to_fact_id).
	facts, _ := b.ListFacts(ctx)
	found := false
	for _, x := range facts {
		if x.ID == f.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("concluded fact missing from facts table")
	}
}

func TestConcludeWrongWorkerRejected(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	id, _ := b.CreateIntent(ctx, Intent{Description: "explore X", Creator: "reason"})
	_ = b.Claim(ctx, id, "w1")
	// w2 must not be able to conclude w1's intent.
	if _, err := b.Conclude(ctx, id, "w2", "stolen"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("conclude by wrong worker = %v, want ErrNotFound", err)
	}
}

func TestReleasePreventsOrphan(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	id, _ := b.CreateIntent(ctx, Intent{Description: "explore X", Creator: "reason"})
	_ = b.Claim(ctx, id, "w1")
	// Worker cancels / crashes before concluding: release hands it back.
	if err := b.Release(ctx, id, "w1"); err != nil {
		t.Fatal(err)
	}
	// Another worker can now claim it (the orphan-intent bug stays dead).
	if err := b.Claim(ctx, id, "w2"); err != nil {
		t.Fatalf("reclaim after release: %v", err)
	}
}

func TestCheckpointSurvivesAcrossBoards(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "board.db")

	b1, err := OpenBoard(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := b1.SetCheckpoint(ctx, "execute", []byte(`{"done":"a"}`)); err != nil {
		t.Fatal(err)
	}
	b1.Close()

	// Reopen the same file — the checkpoint must persist (continuity).
	b2, err := OpenBoard(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()
	c, err := b2.GetCheckpoint(ctx, "execute")
	if err != nil {
		t.Fatal(err)
	}
	if c.Phase != "execute" || string(c.Payload) != `{"done":"a"}` {
		t.Fatalf("checkpoint = %+v", c)
	}
}

func TestGraphSnapshot(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	_, _ = b.CreateFact(ctx, Fact{Description: "f1", Source: "origin"})
	id, _ := b.CreateIntent(ctx, Intent{Description: "i1", Creator: "reason"})
	_ = b.Claim(ctx, id, "w1")
	g, err := b.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Facts) != 1 || len(g.Intents) != 1 {
		t.Fatalf("graph = %+v", g)
	}
}

// TestConcurrentClaimExactlyOnce verifies the stigmergy guarantee: when N
// workers race to claim N intents, each intent is claimed by exactly one
// worker, never double-claimed, never double-concluded.
func TestConcurrentClaimExactlyOnce(t *testing.T) {
	b := newBoard(t)
	ctx := context.Background()
	const n = 20
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		id, err := b.CreateIntent(ctx, Intent{Description: "explore", Creator: "reason"})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}

	var mu sync.Mutex
	claimed := make(map[string]string) // intent id -> worker
	var wg sync.WaitGroup
	for w := 0; w < n; w++ {
		wg.Add(1)
		go func(worker string) {
			defer wg.Done()
			// Each worker tries every intent until it owns one.
			for _, id := range ids {
				if err := b.Claim(ctx, id, worker); err == nil {
					mu.Lock()
					claimed[id] = worker
					mu.Unlock()
					return
				}
			}
		}(string(rune('a' + w)))
	}
	wg.Wait()

	if len(claimed) != n {
		t.Fatalf("claimed %d intents, want %d (some were double-claimed/stranded)", len(claimed), n)
	}
	// Every intent must have exactly one owner.
	intents, _ := b.ListIntents(ctx)
	for _, it := range intents {
		if it.Status != IntentClaimed {
			t.Fatalf("intent %s status=%s, want claimed", it.ID, it.Status)
		}
		if it.Worker == "" {
			t.Fatalf("intent %s has no worker", it.ID)
		}
	}
}
