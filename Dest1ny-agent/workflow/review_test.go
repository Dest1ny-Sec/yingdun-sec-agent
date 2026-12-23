package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/destiny/destiny-agent/core"
	"path/filepath"
	"testing"
)

type reviewProvider struct{ calls int }

func (p *reviewProvider) Complete(context.Context, string, string, string) (string, error) {
	p.calls++
	return `{"issues":["unverified assumption"],"suggestions":["check the actual artifact"]}`, nil
}
func TestBlindspotReviewTriggeredOnRepeatedRejectionOnly(t *testing.T) {
	b, err := core.OpenBoard(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	p := &reviewProvider{}
	a := Agent{Board: b, Provider: p}
	req := core.Request{State: core.State{Feedback: "artifact incomplete"}}
	for i := 0; i < 3; i++ {
		if _, err := a.reject(context.Background(), req.State.Feedback); err != nil {
			t.Fatal(err)
		}
		if err := a.reviewIfStuck(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		if i == 0 && p.calls != 0 {
			t.Fatal("reviewed before repeated failure")
		}
	}
	if p.calls != 1 {
		t.Fatal("review repeated without new feedback", p.calls)
	}
	g, err := b.Graph(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Facts) != 1 || g.Facts[0].Source != "review_hint" {
		t.Fatal(g.Facts)
	}
}

type capturePlanner struct {
	user     string
	response string
}

func (p *capturePlanner) Complete(_ context.Context, _, _, user string) (string, error) {
	p.user = user
	return p.response, nil
}
func TestPlannerReceivesBoundedMemoryAndResolvesDependencyKeys(t *testing.T) {
	g := core.Graph{Facts: []core.Fact{{ID: "goal", Source: "goal", Description: "objective"}}}
	for i := 0; i < 500; i++ {
		g.Facts = append(g.Facts, core.Fact{ID: fmt.Sprint(i), Description: "old observation"})
	}
	provider := &capturePlanner{response: `{"kind":"intents","intents":[{"key":"child","description":"consume","depends_on":["parent"]},{"key":"parent","description":"produce"}]}`}
	decision, err := (livePlanner{provider, core.Task{Objective: "objective"}}).Plan(context.Background(), g)
	if err != nil {
		t.Fatal(err)
	}
	var request struct{ Graph core.Graph }
	if err := json.Unmarshal([]byte(provider.user), &request); err != nil {
		t.Fatal(err)
	}
	if len(request.Graph.Facts) > 32 {
		t.Fatal("planner received full history", len(request.Graph.Facts))
	}
	if len(decision.Intents) != 2 || len(decision.Intents[0].DependsOn) != 1 || decision.Intents[0].DependsOn[0] != decision.Intents[1].ID {
		t.Fatal("dependency aliases were not resolved", decision.Intents)
	}
}
