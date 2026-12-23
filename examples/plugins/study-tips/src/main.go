// Command study-tips is an example Atrium WASM plugin. It exposes the "tip"
// action and returns a localized study tip.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

type input struct {
	Kind    string `json:"kind"`
	Action  string `json:"action"`
	Locale  string `json:"locale"`
	Request struct {
		Method string            `json:"method"`
		Query  map[string]string `json:"query"`
	} `json:"request"`
	Config map[string]any `json:"config"`
}

type output struct {
	Plugin string `json:"plugin"`
	Title  string `json:"title"`
	Text   string `json:"text"`
	Locale string `json:"locale"`
}

type tip struct {
	Title string
	Text  string
}

var tips = map[string][]tip{
	"en": {
		{Title: "Active recall", Text: "Close your notes and write down everything you remember, then check what you missed."},
		{Title: "Pomodoro", Text: "Study for 25 focused minutes, take a 5-minute break, and repeat."},
		{Title: "Teach it back", Text: "Explain the lesson out loud as if you were teaching a classmate."},
	},
	"fr": {
		{Title: "Rappel actif", Text: "Fermez vos notes et écrivez tout ce dont vous vous souvenez, puis vérifiez ce qui manque."},
		{Title: "Pomodoro", Text: "Travaillez 25 minutes sans distraction, faites une pause de 5 minutes, puis recommencez."},
		{Title: "Expliquer à voix haute", Text: "Expliquez la leçon à voix haute comme si vous l'enseigniez à un camarade."},
	},
}

func main() {
	if len(os.Args) < 3 || os.Args[1] != "action" || os.Args[2] != "tip" {
		fail("unsupported invocation")
	}
	var in input
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		fail("invalid input: " + err.Error())
	}

	lang := strings.ToLower(strings.TrimSpace(in.Request.Query["lang"]))
	if lang == "" {
		lang = strings.ToLower(strings.TrimSpace(in.Locale))
	}
	if lang == "" {
		if configured, ok := in.Config["default_locale"].(string); ok {
			lang = strings.ToLower(strings.TrimSpace(configured))
		}
	}
	if strings.HasPrefix(lang, "fr") {
		lang = "fr"
	} else {
		lang = "en"
	}

	list := tips[lang]
	chosen := list[time.Now().YearDay()%len(list)]
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(output{
		Plugin: "study-tips",
		Title:  chosen.Title,
		Text:   chosen.Text,
		Locale: lang,
	}); err != nil {
		fail("encode output: " + err.Error())
	}
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}
