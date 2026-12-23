package plugin

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestParseWidgetDocument(t *testing.T) {
	valid := `{
	  "kind": "atrium.widget",
	  "version": 1,
	  "title": "Study summary",
	  "elements": [
	    {"type": "heading", "text": "Today"},
	    {"type": "text", "text": "Review your notes."},
	    {"type": "badge", "label": "3 due", "tone": "warning"},
	    {"type": "stat", "label": "Session", "value": "25 min"},
	    {"type": "list", "items": ["Recall", "Practice"]},
	    {"type": "link", "label": "Courses", "href": "/"},
	    {"type": "divider"}
	  ]
	}`
	doc, err := ParseWidgetDocument(json.RawMessage(valid))
	if err != nil {
		t.Fatalf("ParseWidgetDocument: %v", err)
	}
	if doc.Title != "Study summary" || len(doc.Elements) != 7 || doc.Elements[4].Items[1] != "Practice" {
		t.Fatalf("unexpected document: %+v", doc)
	}
	links := `{"kind":"atrium.widget","version":1,"elements":[
	  {"type":"link","label":"External","href":"https://example.com/path?x=1"},
	  {"type":"link","label":"Internal","href":"/courses/abc?tab=1"}
	]}`
	if _, err := ParseWidgetDocument(json.RawMessage(links)); err != nil {
		t.Fatalf("valid links rejected: %v", err)
	}

	cases := []struct {
		name string
		body string
	}{
		{"invalid json", `{`},
		{"unknown field", `{"kind":"atrium.widget","version":1,"extra":true,"elements":[{"type":"divider"}]}`},
		{"wrong kind", `{"kind":"other","version":1,"elements":[{"type":"divider"}]}`},
		{"wrong version", `{"kind":"atrium.widget","version":2,"elements":[{"type":"divider"}]}`},
		{"title too long", `{"kind":"atrium.widget","version":1,"title":"` + strings.Repeat("x", 201) + `","elements":[{"type":"divider"}]}`},
		{"no elements", `{"kind":"atrium.widget","version":1,"elements":[]}`},
		{"too many elements", `{"kind":"atrium.widget","version":1,"elements":[` + strings.Repeat(`{"type":"divider"},`, 49) + `{"type":"divider"},{"type":"divider"}]}`},
		{"unknown element", `{"kind":"atrium.widget","version":1,"elements":[{"type":"iframe","text":"x"}]}`},
		{"empty heading", `{"kind":"atrium.widget","version":1,"elements":[{"type":"heading","text":"   "}]}`},
		{"heading too long", `{"kind":"atrium.widget","version":1,"elements":[{"type":"heading","text":"` + strings.Repeat("x", 201) + `"}]}`},
		{"text too long", `{"kind":"atrium.widget","version":1,"elements":[{"type":"text","text":"` + strings.Repeat("x", 2001) + `"}]}`},
		{"bad tone", `{"kind":"atrium.widget","version":1,"elements":[{"type":"badge","label":"x","tone":"danger"}]}`},
		{"badge missing label", `{"kind":"atrium.widget","version":1,"elements":[{"type":"badge","tone":"success"}]}`},
		{"stat missing value", `{"kind":"atrium.widget","version":1,"elements":[{"type":"stat","label":"A"}]}`},
		{"empty list", `{"kind":"atrium.widget","version":1,"elements":[{"type":"list","items":[]}]}`},
		{"too many items", `{"kind":"atrium.widget","version":1,"elements":[{"type":"list","items":[` + strings.Repeat(`"x",`, 20) + `"x"]}]}`},
		{"long item", `{"kind":"atrium.widget","version":1,"elements":[{"type":"list","items":["` + strings.Repeat("x", 301) + `"]}]}`},
		{"javascript link", `{"kind":"atrium.widget","version":1,"elements":[{"type":"link","label":"x","href":"javascript:alert(1)"}]}`},
		{"protocol relative link", `{"kind":"atrium.widget","version":1,"elements":[{"type":"link","label":"x","href":"//evil.com"}]}`},
		{"ftp link", `{"kind":"atrium.widget","version":1,"elements":[{"type":"link","label":"x","href":"ftp://example.com"}]}`},
		{"userinfo link", `{"kind":"atrium.widget","version":1,"elements":[{"type":"link","label":"x","href":"https://user@example.com"}]}`},
		{"space link", `{"kind":"atrium.widget","version":1,"elements":[{"type":"link","label":"x","href":"/a b"}]}`},
		{"link missing label", `{"kind":"atrium.widget","version":1,"elements":[{"type":"link","label":"","href":"/"}]}`},
		{"label too long", `{"kind":"atrium.widget","version":1,"elements":[{"type":"badge","label":"` + strings.Repeat("x", 101) + `"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseWidgetDocument(json.RawMessage(tc.body)); !errors.Is(err, ErrInvalidWidget) {
				t.Fatalf("expected ErrInvalidWidget, got %v", err)
			}
		})
	}
}
