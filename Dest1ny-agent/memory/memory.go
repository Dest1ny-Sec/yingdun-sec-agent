// Package memory builds bounded prompt views while keeping the full history in SQLite.
package memory

import (
	"github.com/destiny/destiny-agent/core"
	"sort"
	"strings"
	"unicode"
)

func tokens(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		m[w] = true
		for _, r := range w {
			if unicode.Is(unicode.Han, r) {
				m[string(r)] = true
			}
		}
	}
	return m
}
func Search(g core.Graph, query string, limit int) []core.Fact {
	if limit <= 0 {
		limit = 12
	}
	q := tokens(query)
	type scored struct {
		f core.Fact
		s int
	}
	list := []scored{}
	for _, f := range g.Facts {
		score := 0
		if f.ID == query {
			score = 1000
		}
		for w := range tokens(f.Description) {
			if q[w] {
				score++
			}
		}
		if score > 0 {
			list = append(list, scored{f, score})
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].s != list[j].s {
			return list[i].s > list[j].s
		}
		return list[i].f.CreatedAt.After(list[j].f.CreatedAt)
	})
	out := []core.Fact{}
	for _, x := range list {
		out = append(out, x.f)
		if len(out) >= limit {
			break
		}
	}
	return out
}
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "… [use recall_history for full content]"
	}
	return s
}
func View(g core.Graph, query string, limit int) core.Graph {
	if limit <= 0 {
		limit = 24
	}
	out := core.Graph{}
	seen := map[string]bool{}
	add := func(f core.Fact) {
		if !seen[f.ID] && len(out.Facts) < limit {
			seen[f.ID] = true
			f.Description = clip(f.Description, 1600)
			out.Facts = append(out.Facts, f)
		}
	}
	// Protect task anchor and latest feedback; old feedback remains searchable.
	for _, source := range []string{"goal", "origin", "verification", "review_hint"} {
		for i := len(g.Facts) - 1; i >= 0; i-- {
			if g.Facts[i].Source == source {
				add(g.Facts[i])
				break
			}
		}
	}
	for _, f := range Search(g, query, limit/2) {
		add(f)
	}
	for i := len(g.Facts) - 1; i >= 0 && len(out.Facts) < limit; i-- {
		add(g.Facts[i])
	}
	for _, f := range g.NewFacts {
		if seen[f.ID] {
			f.Description = clip(f.Description, 1600)
			out.NewFacts = append(out.NewFacts, f)
		}
	}
	for _, i := range g.Intents {
		if len(out.Intents) >= 64 {
			break
		}
		if i.Status == core.IntentOpen || i.Status == core.IntentClaimed {
			i.Description = clip(i.Description, 1000)
			out.Intents = append(out.Intents, i)
		}
	}
	// Recent terminal intent summaries; full nodes can be searched on demand.
	count := 0
	for i := len(g.Intents) - 1; i >= 0 && count < 12; i-- {
		s := g.Intents[i]
		if s.Status != core.IntentOpen && s.Status != core.IntentClaimed {
			s.Description = clip(s.Description, 500)
			out.Intents = append(out.Intents, s)
			count++
		}
	}
	cps := append([]core.Checkpoint{}, g.Checkpoints...)
	sort.SliceStable(cps, func(i, j int) bool { return cps[i].UpdatedAt.Before(cps[j].UpdatedAt) })
	for i := len(cps) - 1; i >= 0 && len(out.Checkpoints) < 8; i-- {
		cp := cps[i]
		if strings.HasPrefix(cp.Phase, "intent:") {
			cp.Payload = []byte(clip(string(cp.Payload), 2000))
			out.Checkpoints = append(out.Checkpoints, cp)
		}
	}
	return out
}

func Steps(g core.Graph, query string, limit int) []core.Intent {
	q := tokens(query)
	out := []core.Intent{}
	for i := len(g.Intents) - 1; i >= 0 && len(out) < limit; i-- {
		it := g.Intents[i]
		match := it.ID == query
		for w := range tokens(it.Description) {
			if q[w] {
				match = true
			}
		}
		if match {
			out = append(out, it)
		}
	}
	return out
}
