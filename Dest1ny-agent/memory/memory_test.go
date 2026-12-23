package memory

import (
	"fmt"
	"github.com/destiny/destiny-agent/core"
	"testing"
)

func TestBoundedViewRetainsAnchorsAndRecallsOldFact(t *testing.T) {
	g := core.Graph{Facts: []core.Fact{{ID: "goal", Source: "goal", Description: "task objective"}, {ID: "old", Description: "rare_identifier prior verification"}}}
	for i := 0; i < 500; i++ {
		g.Facts = append(g.Facts, core.Fact{ID: fmt.Sprint(i), Description: "irrelevant observation"})
	}
	view := View(g, "rare_identifier", 20)
	if len(view.Facts) > 20 {
		t.Fatal("unbounded prompt")
	}
	have := map[string]bool{}
	for _, f := range view.Facts {
		have[f.ID] = true
	}
	if !have["goal"] || !have["old"] {
		t.Fatal("lost anchor or relevant old fact")
	}
	if len(g.Facts) != 502 {
		t.Fatal("mutated durable history")
	}
}
