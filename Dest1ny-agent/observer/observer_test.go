package observer

import (
	"context"
	"strings"
	"testing"

	"github.com/destiny/destiny-agent/core"
)

func TestMechanicalObserve(t *testing.T) {
	g := core.Graph{
		Facts: []core.Fact{
			{ID: "origin", Source: "origin", Description: "origin"},
			{ID: "goal", Source: "goal", Description: "goal"},
			{ID: "f1", Source: "intent:a", Description: "found /admin"},
		},
		Intents: []core.Intent{
			{ID: "a", Status: core.IntentConcluded, Description: "probe /admin"},
			{ID: "b", Status: core.IntentFailed, Description: "brute login"},
			{ID: "c", Status: core.IntentOpen, Description: "test IDOR"},
		},
	}
	m, err := (Mechanical{}).Observe(context.Background(), g)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Confirmed) != 2 { // tried /admin + fact /admin
		t.Fatalf("confirmed = %v", m.Confirmed)
	}
	if len(m.Forbid) != 1 || !strings.Contains(m.Forbid[0], "brute login") {
		t.Fatalf("forbid = %v", m.Forbid)
	}
	if len(m.Angles) != 1 || !strings.Contains(m.Angles[0], "IDOR") {
		t.Fatalf("angles = %v", m.Angles)
	}
}

func TestRenderEmptyMap(t *testing.T) {
	out := Render(Map{})
	if !strings.Contains(out, "no prior state") {
		t.Fatalf("empty map render = %q", out)
	}
}

func TestRenderFullMap(t *testing.T) {
	out := Render(Map{
		Confirmed: []string{"tried /x"},
		Lock:      []string{"flag in /admin"},
		Angles:    []string{"IDOR"},
		Forbid:    []string{"dirbust"},
	})
	for _, want := range []string{"<heimdall-map>", "CONFIRMED:", "LOCK:", "ANGLES:", "FORBID:", "tried /x", "dirbust"} {
		if !strings.Contains(out, want) {
			t.Fatalf("render missing %q:\n%s", want, out)
		}
	}
}

func TestReadOnlyToolsNoWriteNoBash(t *testing.T) {
	tools := ReadOnlyTools()
	// An observer must only get non-mutating, non-network tools.
	allowed := map[string]bool{"Read": true, "Grep": true, "LS": true}
	for _, tl := range tools {
		if !allowed[tl.Name()] {
			t.Fatalf("observer exposes a non-read-only tool: %q", tl.Name())
		}
	}
	// write/bash/web fetch must NOT be present.
	for _, banned := range []string{"Write", "Bash", "WebFetch"} {
		for _, tl := range tools {
			if tl.Name() == banned {
				t.Fatalf("observer must not expose %q", banned)
			}
		}
	}
}
