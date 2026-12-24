package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestDocListMatchesDocs закрепляет инвариант: экран «Документация» в дашборде
// (DocList) и встроенные документы MCP (Docs + enum read_doc) — один и тот же набор.
func TestDocListMatchesDocs(t *testing.T) {
	list := DocList()
	docs := Docs()

	if len(list) != len(docs) {
		t.Fatalf("DocList has %d entries, Docs has %d", len(list), len(docs))
	}
	seen := map[string]bool{}
	groups := map[string]bool{}
	for _, m := range list {
		if m.Slug == "" || m.Title == "" || m.Group == "" {
			t.Fatalf("incomplete DocMeta: %+v", m)
		}
		if seen[m.Slug] {
			t.Fatalf("duplicate slug in DocList: %q", m.Slug)
		}
		seen[m.Slug] = true
		groups[m.Group] = true
		if strings.TrimSpace(docs[m.Slug]) == "" {
			t.Errorf("DocList slug %q has no document body", m.Slug)
		}
	}
	for slug := range docs {
		if !seen[slug] {
			t.Errorf("Docs slug %q is missing from DocList", slug)
		}
	}
	if len(groups) < 2 {
		t.Errorf("expected several groups, got %d", len(groups))
	}

	// enum read_doc должен совпадать с набором slug.
	var schema struct {
		Properties struct {
			Slug struct {
				Enum []string `json:"enum"`
			} `json:"slug"`
		} `json:"properties"`
	}
	tool := toolReadDoc(Deps{Docs: docs})
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
		t.Fatalf("read_doc schema: %v", err)
	}
	if len(schema.Properties.Slug.Enum) != len(docs) {
		t.Fatalf("read_doc enum has %d values, Docs has %d", len(schema.Properties.Slug.Enum), len(docs))
	}
	for _, s := range schema.Properties.Slug.Enum {
		if !seen[s] {
			t.Errorf("read_doc enum slug %q is not in DocList", s)
		}
	}
}
