package knowledge

import (
	"strings"
	"testing"
)

func TestIndexIsNonEmpty(t *testing.T) {
	idx := Index()
	if len(idx) < 40 {
		t.Fatalf("expected the full playbook (49 technique notes + arsenal), got %d entries", len(idx))
	}
	for _, d := range idx {
		if d.Name == "" {
			t.Fatal("entry with empty name")
		}
	}
}

func TestGetKnownDoc(t *testing.T) {
	d, ok := Get("ssrf-test")
	if !ok {
		t.Fatal("ssrf-test should exist")
	}
	if !strings.Contains(strings.ToUpper(d.Content), "SSRF") {
		t.Fatal("ssrf-test content does not mention SSRF")
	}
	if d.Title == "" {
		t.Fatal("missing title")
	}
}

func TestGetAcceptsDotMD(t *testing.T) {
	if _, ok := Get("ssrf-test.md"); !ok {
		t.Fatal("Get should tolerate a .md suffix")
	}
}

func TestGetRejectsTraversal(t *testing.T) {
	for _, name := range []string{"../etc/passwd", "a/b", "", "nope-does-not-exist"} {
		if _, ok := Get(name); ok {
			t.Fatalf("Get(%q) should fail", name)
		}
	}
}

func TestSearchRanksRelevantFirst(t *testing.T) {
	hits := Search([]string{"ssrf"}, 3)
	if len(hits) == 0 {
		t.Fatal("search for ssrf returned nothing")
	}
	if hits[0].Name != "ssrf-test" {
		t.Fatalf("top hit = %q, want ssrf-test", hits[0].Name)
	}
}

func TestSearchRespectsLimit(t *testing.T) {
	hits := Search([]string{"test"}, 2)
	if len(hits) > 2 {
		t.Fatalf("limit ignored: got %d", len(hits))
	}
}

func TestSearchEmptyTerms(t *testing.T) {
	if got := Search(nil, 3); len(got) != 0 {
		t.Fatalf("empty terms should match nothing, got %d", len(got))
	}
}

func TestQuickCardHasEntryGate(t *testing.T) {
	card := QuickCard()
	if len(card) < 500 {
		t.Fatalf("quick card too small (%d bytes); it should carry the routing table", len(card))
	}
	// The playbook tells the agent to read the short table before opening a module.
	if !strings.Contains(card, "打穿") && !strings.Contains(card, "速查") && !strings.Contains(card, "索引") {
		t.Fatalf("quick card does not look like the routing reference:\n%.300s", card)
	}
}
