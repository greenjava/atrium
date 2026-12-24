//go:build wasip1

// Command widget-demo is an example Atrium WASM plugin that returns declarative
// UI widget documents rendered by the host React application.
package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
)

type input struct {
	Kind    string `json:"kind"`
	Action  string `json:"action"`
	Locale  string `json:"locale"`
	Request struct {
		Method string            `json:"method"`
		Path   string            `json:"path"`
		Query  map[string]string `json:"query"`
	} `json:"request"`
}

type element = map[string]any

func main() {
	if len(os.Args) < 3 || os.Args[1] != "action" {
		fail("unsupported invocation")
	}
	var in input
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		fail("invalid input: " + err.Error())
	}
	french := strings.HasPrefix(strings.ToLower(strings.TrimSpace(in.Locale)), "fr")
	switch os.Args[2] {
	case "dashboard":
		dashboard(french)
	case "course":
		course(in, french)
	case "admin":
		adminWidget(french)
	default:
		fail("unknown action")
	}
}

func dashboard(french bool) {
	text := "Short focused sessions and active recall help you retain more."
	label := "Recommended session"
	value := "25 min"
	items := []string{
		"Close your notes and recall key ideas.",
		"Explain the lesson aloud.",
		"Review mistakes the next day.",
	}
	link := "Back to courses"
	if french {
		text = "Des séances courtes et le rappel actif vous aident à mieux mémoriser."
		label = "Séance recommandée"
		value = "25 min"
		items = []string{
			"Fermez vos notes et rappelez les idées clés.",
			"Expliquez la leçon à voix haute.",
			"Revoyez vos erreurs le lendemain.",
		}
		link = "Retour aux cours"
	}
	encode(map[string]any{
		"kind":    "atrium.widget",
		"version": 1,
		"title":   "Study summary",
		"elements": []element{
			{"type": "text", "text": text},
			{"type": "stat", "label": label, "value": value},
			{"type": "list", "items": items},
			{"type": "link", "label": link, "href": "/"},
		},
	})
}

func course(in input, french bool) {
	title := strings.TrimSpace(in.Request.Query["course_title"])
	if title == "" {
		title = strings.TrimSpace(in.Request.Query["course_id"])
	}
	if title == "" {
		title = "Course"
	}
	description := "This widget received course context from the host."
	if french {
		description = "Ce widget a reçu le contexte du cours depuis l'hôte."
	}
	href := "/"
	if courseID := strings.TrimSpace(in.Request.Query["course_id"]); courseID != "" {
		href = "/courses/" + url.PathEscape(courseID)
	}
	encode(map[string]any{
		"kind":    "atrium.widget",
		"version": 1,
		"title":   "Course widget",
		"elements": []element{
			{"type": "text", "text": description},
			{"type": "stat", "label": "Course", "value": title},
			{"type": "badge", "label": "Course slot", "tone": "success"},
			{"type": "link", "label": title, "href": href},
		},
	})
}

func adminWidget(french bool) {
	text := "This admin-only widget is visible to organization owners."
	if french {
		text = "Ce widget d’administration est réservé aux propriétaires de l’organisation."
	}
	encode(map[string]any{
		"kind":    "atrium.widget",
		"version": 1,
		"title":   "Admin overview",
		"elements": []element{
			{"type": "text", "text": text},
			{"type": "stat", "label": "Slot", "value": "admin"},
			{"type": "badge", "label": "Owner only", "tone": "warning"},
		},
	})
}

func encode(document map[string]any) {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(document); err != nil {
		fail("encode output: " + err.Error())
	}
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}
