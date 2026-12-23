// Command course-journal is an example Atrium WASM plugin. It subscribes to
// domain events, appends them to a JSON file in its sandboxed /data directory,
// and exposes a "summary" action to read them back.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

const (
	journalPath = "/data/journal.json"
	maxEntries  = 200
)

type input struct {
	Kind    string `json:"kind"`
	Event   string `json:"event"`
	Action  string `json:"action"`
	Payload struct {
		OrgID      string         `json:"org_id"`
		ActorID    string         `json:"actor_id"`
		TargetType string         `json:"target_type"`
		TargetID   string         `json:"target_id"`
		Data       map[string]any `json:"data,omitempty"`
	} `json:"payload"`
}

type journalEntry struct {
	Event      string         `json:"event"`
	At         string         `json:"at"`
	ActorID    string         `json:"actor_id"`
	TargetType string         `json:"target_type"`
	TargetID   string         `json:"target_id"`
	Data       map[string]any `json:"data,omitempty"`
}

func main() {
	if len(os.Args) < 2 {
		fail("unsupported invocation")
	}
	var in input
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		fail("invalid input: " + err.Error())
	}

	switch os.Args[1] {
	case "event":
		appendEntry(in)
	case "action":
		if len(os.Args) < 3 || os.Args[2] != "summary" {
			fail("unknown action")
		}
		entries, err := readJournal()
		if err != nil {
			fail("read journal: " + err.Error())
		}
		encode(map[string]any{
			"plugin":  "course-journal",
			"count":   len(entries),
			"entries": entries,
		})
	default:
		fail("unsupported invocation")
	}
}

func appendEntry(in input) {
	entries, err := readJournal()
	if err != nil {
		fail("read journal: " + err.Error())
	}
	entries = append(entries, journalEntry{
		Event:      in.Event,
		At:         time.Now().UTC().Format(time.RFC3339),
		ActorID:    in.Payload.ActorID,
		TargetType: in.Payload.TargetType,
		TargetID:   in.Payload.TargetID,
		Data:       in.Payload.Data,
	})
	if len(entries) > maxEntries {
		entries = entries[len(entries)-maxEntries:]
	}
	raw, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		fail("encode journal: " + err.Error())
	}
	tmp := journalPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		fail("write journal: " + err.Error())
	}
	if err := os.Rename(tmp, journalPath); err != nil {
		fail("commit journal: " + err.Error())
	}
}

func readJournal() ([]journalEntry, error) {
	raw, err := os.ReadFile(journalPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []journalEntry{}, nil
		}
		return nil, err
	}
	entries := []journalEntry{}
	if strings.TrimSpace(string(raw)) == "" {
		return entries, nil
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func encode(value any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		fail("encode output: " + err.Error())
	}
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}
