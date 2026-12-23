package runner

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/destiny/destiny-agent/core"
)

// Exercise the real engine + scripted provider across the full lifecycle
// without any paid API or network.
func TestEngineLifecycleWithScript(t *testing.T) {
	script := ScriptProvider{
		"execute": {Status: "ready", Result: "candidate", Checkpoint: "prepared"},
		"verify":  {Status: "accepted", Checkpoint: "checked"},
		"submit":  {Status: "submitted", Receipt: "verified destination"},
	}
	e := core.Engine{
		Agent:     Agent{Provider: script},
		StatePath: filepath.Join(t.TempDir(), "state.json"),
	}
	state, err := e.Run(context.Background(), core.Task{
		Objective:  "test",
		Acceptance: []string{"check"},
		Submission: "test destination",
	})
	if err != nil {
		t.Fatal(err)
	}
	if state.Phase != "done" {
		t.Fatalf("phase = %q, want done", state.Phase)
	}
	if state.Receipt != "verified destination" {
		t.Fatalf("receipt = %q", state.Receipt)
	}
}

func TestParseOutcomeToleratesFence(t *testing.T) {
	out, err := ParseOutcome("```json\n{\"status\":\"ready\",\"result\":\"x\"}\n```")
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "ready" || out.Result != "x" {
		t.Fatalf("unexpected outcome: %+v", out)
	}
}

func TestParseOutcomeRejectsEmpty(t *testing.T) {
	if _, err := ParseOutcome("   "); err == nil {
		t.Fatal("expected error for empty outcome")
	}
}

func TestScriptProviderMissingPhase(t *testing.T) {
	if _, err := (ScriptProvider{"execute": {Status: "ready"}}).Complete(context.Background(), "verify", "", ""); err == nil {
		t.Fatal("expected error for missing phase")
	}
}

func TestParseOutcomeWithPrefixSuffixAndBraces(t *testing.T) {
	out, err := ParseOutcome(`some explanation {invalid} then {"status":"ready","result":"a } inside a string"} trailing prose`)
	if err != nil || out.Status != "ready" {
		t.Fatal(out, err)
	}
}
