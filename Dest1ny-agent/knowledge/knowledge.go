// Package knowledge serves the embedded SRC hunting playbook.
//
// The playbook is a curated knowledge base (49 technique notes, a payload
// arsenal and a quick-reference card) distilled from field SRC work. Dumping
// it into the planner prompt would blow up the context on every turn, so it is
// embedded in the binary and served on demand: the agent looks up a technique
// when it decides the technique is relevant.
//
// The distinction that matters: the playbook tells the agent HOW to test;
// the SRC gate in package verifier decides WHETHER a result is a real
// vulnerability. Knowledge never widens the gate.
package knowledge

import (
	"embed"
	"io/fs"
	"sort"
	"strings"
)

//go:embed src
var files embed.FS

// Doc is one playbook entry.
type Doc struct {
	Name    string // file name without extension, e.g. "ssrf-test"
	Title   string // first heading, if any
	Content string
}

// Index lists every entry (sorted by name) without their bodies.
func Index() []Doc {
	out := []Doc{}
	_ = fs.WalkDir(files, "src", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(p, ".md") {
			return nil
		}
		name := strings.TrimSuffix(path(p), ".md")
		out = append(out, Doc{Name: name, Title: firstHeading(p)})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns the full text of one entry by name (without .md).
func Get(name string) (Doc, bool) {
	name = strings.TrimSuffix(strings.TrimSpace(name), ".md")
	if name == "" || strings.ContainsAny(name, `/\`) {
		return Doc{}, false
	}
	b, err := files.ReadFile("src/" + name + ".md")
	if err != nil {
		return Doc{}, false
	}
	return Doc{Name: name, Title: firstHeading("src/" + name + ".md"), Content: string(b)}, true
}

// Search returns entries whose name or body mentions any of the terms.
// Results are capped so a broad query cannot flood the context.
func Search(terms []string, limit int) []Doc {
	if limit <= 0 {
		limit = 5
	}
	lower := make([]string, 0, len(terms))
	for _, t := range terms {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			lower = append(lower, t)
		}
	}
	if len(lower) == 0 {
		return nil
	}
	type scored struct {
		doc   Doc
		score int
	}
	var hits []scored
	for _, d := range Index() {
		body, err := files.ReadFile("src/" + d.Name + ".md")
		if err != nil {
			continue
		}
		name := strings.ToLower(d.Name + " " + d.Title)
		text := strings.ToLower(string(body))
		// A hit in the name/title identifies the technique; a hit in the body
		// is often a cross-reference ("see also SSRF"), so it must not
		// outrank the dedicated note. Weight name matches far higher.
		score := 0
		for _, t := range lower {
			score += 100 * strings.Count(name, t)
			score += strings.Count(text, t)
		}
		if score > 0 {
			hits = append(hits, scored{doc: Doc{Name: d.Name, Title: d.Title, Content: string(body)}, score: score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]Doc, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.doc)
	}
	return out
}

// QuickCard returns the short "打穿短表" reference and the knowledge README,
// which together form the entry gate the playbook expects the agent to read
// before opening a technique module.
func QuickCard() string {
	var b strings.Builder
	for _, name := range []string{"src/打穿短表", "README"} {
		if d, ok := Get(name); ok {
			b.WriteString(d.Content)
			b.WriteString("\n\n")
		}
	}
	return strings.TrimSpace(b.String())
}

func path(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

func firstHeading(p string) string {
	b, err := files.ReadFile(p)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
	}
	return ""
}
