// Package observer is the Sidecar Observer: it does not act on the target,
// it only reads the board (and work dir) and compresses each completed round
// into a short "map" that the next round's prompt injects. This is the
// serial-first TSecBench strategy distilled from Heimdall's Circle-of-Circles
// outer ring: the executor rotates, the observer records what was tried and
// what remains, so a later round never re-walks a dead end.
//
// The observer gets only read tools (read/grep/ls — no bash, no http), so it
// can never "jump in" and attack; it can only observe and advise.
package observer

import (
	"context"
	"fmt"
	"strings"

	"github.com/Autumn-27/norma/tool"
	"github.com/destiny/destiny-agent/core"
)

// Map is the compressed, injectable state the observer produces after a
// round. Field semantics follow Heimdall's <heimdall-map>:
//
//   - Confirmed: what was tried and the observed outcome.
//   - Lock:      what the task is really about, where the flag likely is,
//     and what makes it hard.
//   - Angles:    still-plausible directions, ordered (brute-force last).
//   - Forbid:    low-value grinding to avoid (dirbust, blind brute, ...).
type Map struct {
	Confirmed []string `json:"confirmed"`
	Lock      []string `json:"lock"`
	Angles    []string `json:"angles"`
	Forbid    []string `json:"forbid"`
}

// Observer inspects a completed round and returns the next injectable map.
// Implementations own the "thinking"; the mechanical observer below just
// projects board facts so the loop remains testable without a model.
type Observer interface {
	Observe(ctx context.Context, g core.Graph) (Map, error)
}

// Mechanical builds a Map purely from the board graph: concluded intents
// become Confirmed ("tried <desc> -> <fact>"), failed intents become Forbid
// ("dead end: <desc>"), and open intents become Angles ("still open: <desc>").
// It has no judgement of its own — a live LLM observer replaces it later —
// but it is deterministic and never invents a direction.
type Mechanical struct{}

func (Mechanical) Observe(_ context.Context, g core.Graph) (Map, error) {
	m := Map{}
	for _, it := range g.Intents {
		switch it.Status {
		case core.IntentConcluded:
			m.Confirmed = append(m.Confirmed, "tried: "+it.Description)
		case core.IntentFailed:
			m.Forbid = append(m.Forbid, "dead end: "+it.Description)
		case core.IntentOpen, core.IntentClaimed:
			m.Angles = append(m.Angles, "still open: "+it.Description)
		}
	}
	// Non-trivial facts also count as confirmed observations.
	for _, f := range g.Facts {
		if f.Source != "origin" && f.Source != "goal" {
			m.Confirmed = append(m.Confirmed, "fact: "+f.Description)
		}
	}
	return m, nil
}

// Render turns a Map into the <heimdall-map> injection block the next
// round's prompt prepends. An empty map renders to a short "no prior state".
func Render(m Map) string {
	if len(m.Confirmed)+len(m.Lock)+len(m.Angles)+len(m.Forbid) == 0 {
		return "<heimdall-map>\n(no prior state)\n</heimdall-map>"
	}
	var sb strings.Builder
	sb.WriteString("<heimdall-map>\n")
	writeSection := func(name string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&sb, "%s:\n", name)
		for _, it := range items {
			fmt.Fprintf(&sb, "- %s\n", it)
		}
	}
	writeSection("CONFIRMED", m.Confirmed)
	writeSection("LOCK", m.Lock)
	writeSection("ANGLES", m.Angles)
	writeSection("FORBID", m.Forbid)
	sb.WriteString("</heimdall-map>")
	return sb.String()
}

// ReadOnlyTools returns the observer's allowed tool set (read/grep/ls from
// norma), so an observer implementation is structurally incapable of mutating
// state or making network requests.
func ReadOnlyTools() []tool.CoreTool {
	return []tool.CoreTool{tool.NewRead(), tool.NewGrep(), tool.NewLS()}
}
