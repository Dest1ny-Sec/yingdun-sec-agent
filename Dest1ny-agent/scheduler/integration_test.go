package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/destiny/destiny-agent/core"
	"github.com/destiny/destiny-agent/verifier"
	"github.com/destiny/destiny-agent/worker"
)

// fileWritingExecutor produces a real artifact on disk and concludes with the
// fact. This proves the blackboard + worker + verifier chain works end-to-end
// against REAL files, not just in-memory strings.
type fileWritingExecutor struct{ root string }

func (e fileWritingExecutor) Execute(_ context.Context, _ core.Intent, _ core.Board) (worker.Conclusion, error) {
	content := "bubble sort: repeatedly swap adjacent out-of-order elements.\nO(n^2)\n"
	if err := os.WriteFile(filepath.Join(e.root, "delivery.txt"), []byte(content), 0o644); err != nil {
		return worker.Conclusion{DeadEnd: true}, nil
	}
	return worker.Conclusion{Text: "wrote delivery.txt"}, nil
}

// TestEndToEndWriteThenVerify runs the full scheduler loop with a real file
// artifact, then has the verifier mechanically check it against acceptance.
func TestEndToEndToolsThenVerify(t *testing.T) {
	dir := t.TempDir()

	b := newBoard(t)
	sched := &Scheduler{
		Board:    b,
		Planner:  &scriptPlanner{intents: []core.Intent{{Description: "produce delivery", Creator: "reason"}}},
		Executor: fileWritingExecutor{root: dir},
		Cfg:      Config{MaxWorkers: 1, MaxRounds: 4, BootstrapDesc: "initial recon"},
	}
	g, err := sched.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Intents) != 1 || g.Intents[0].Status != core.IntentConcluded {
		t.Fatalf("run did not conclude the intent: %+v", g.Intents)
	}

	// Verify the real artifact against acceptance, mechanically.
	m := verifier.Mechanical{}
	verd, err := m.Validate(context.Background(), verifier.AcceptanceTask{
		Root: dir,
		Acceptance: []string{
			"file:delivery.txt",
			"contains:delivery.txt:bubble sort",
			"contains:delivery.txt:O(n^2)",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !verd.Accepted {
		t.Fatalf("verifier rejected a real artifact: %+v", verd.Reasons)
	}

	// A wrong acceptance must be rejected (verifier is not a rubber stamp).
	verdBad, _ := m.Validate(context.Background(), verifier.AcceptanceTask{
		Root:       dir,
		Acceptance: []string{"contains:delivery.txt:no_such_marker"},
	})
	if verdBad.Accepted {
		t.Fatal("verifier accepted a non-existent marker — trust bug")
	}
}
