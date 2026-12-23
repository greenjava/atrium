package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

const (
	// WidgetDocumentKind identifies a validated widget document returned by a
	// plugin action.
	WidgetDocumentKind    = "atrium.widget"
	WidgetDocumentVersion = 1
	maxWidgetElements     = 50
	maxWidgetText         = 2000
	maxWidgetItems        = 20
)

// ErrInvalidWidget indicates a plugin action returned an invalid widget document.
var ErrInvalidWidget = errors.New("plugin: invalid widget document")

// WidgetElement is one validated element rendered by the host UI.
type WidgetElement struct {
	Type  string   `json:"type"`
	Text  string   `json:"text,omitempty"`
	Label string   `json:"label,omitempty"`
	Value string   `json:"value,omitempty"`
	Href  string   `json:"href,omitempty"`
	Items []string `json:"items,omitempty"`
	Tone  string   `json:"tone,omitempty"`
}

// WidgetDocument is the JSON contract returned by widget actions.
type WidgetDocument struct {
	Kind     string          `json:"kind"`
	Version  int             `json:"version"`
	Title    string          `json:"title,omitempty"`
	Elements []WidgetElement `json:"elements"`
}

var allowedWidgetTones = map[string]bool{
	"": true, "neutral": true, "success": true, "warning": true, "error": true,
}

// ParseWidgetDocument decodes and validates a plugin widget document.
func ParseWidgetDocument(raw json.RawMessage) (WidgetDocument, error) {
	var doc WidgetDocument
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil || ensureEOF(dec) != nil {
		return WidgetDocument{}, fmt.Errorf("%w: must be a JSON object", ErrInvalidWidget)
	}
	if doc.Kind != WidgetDocumentKind {
		return WidgetDocument{}, fmt.Errorf("%w: kind must be %q", ErrInvalidWidget, WidgetDocumentKind)
	}
	if doc.Version != WidgetDocumentVersion {
		return WidgetDocument{}, fmt.Errorf("%w: unsupported version %d", ErrInvalidWidget, doc.Version)
	}
	if utf8.RuneCountInString(strings.TrimSpace(doc.Title)) > 200 {
		return WidgetDocument{}, fmt.Errorf("%w: title is too long", ErrInvalidWidget)
	}
	if len(doc.Elements) < 1 || len(doc.Elements) > maxWidgetElements {
		return WidgetDocument{}, fmt.Errorf("%w: must contain between 1 and %d elements", ErrInvalidWidget, maxWidgetElements)
	}
	for index, element := range doc.Elements {
		if err := validateWidgetElement(element); err != nil {
			return WidgetDocument{}, fmt.Errorf("%w: element %d: %w", ErrInvalidWidget, index, err)
		}
	}
	return doc, nil
}

func validateWidgetElement(element WidgetElement) error {
	if utf8.RuneCountInString(element.Text) > maxWidgetText {
		return errors.New("text is too long")
	}
	if utf8.RuneCountInString(element.Label) > 200 || utf8.RuneCountInString(element.Value) > 200 {
		return errors.New("label or value is too long")
	}
	if len(element.Href) > 1000 {
		return errors.New("href is too long")
	}
	if len(element.Items) > maxWidgetItems {
		return errors.New("list has too many items")
	}
	for _, item := range element.Items {
		if utf8.RuneCountInString(item) > 300 {
			return errors.New("list item is too long")
		}
	}
	switch element.Type {
	case "heading":
		return requireWidgetText("text", element.Text, 200)
	case "text":
		return requireWidgetText("text", element.Text, maxWidgetText)
	case "badge":
		if !allowedWidgetTones[element.Tone] {
			return errors.New("unsupported badge tone")
		}
		return requireWidgetText("label", element.Label, 100)
	case "stat":
		if err := requireWidgetText("label", element.Label, 100); err != nil {
			return err
		}
		return requireWidgetText("value", element.Value, 100)
	case "list":
		if len(element.Items) == 0 {
			return errors.New("list requires items")
		}
		for _, item := range element.Items {
			if err := requireWidgetText("items", item, 300); err != nil {
				return err
			}
		}
		return nil
	case "link":
		if err := requireWidgetText("label", element.Label, 200); err != nil {
			return err
		}
		if !validWidgetHref(element.Href) {
			return errors.New("href must be a site-relative path or an http(s) URL")
		}
		return nil
	case "divider":
		return nil
	default:
		return fmt.Errorf("unsupported element type %q", element.Type)
	}
}

func requireWidgetText(field, value string, max int) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("%s must not be empty", field)
	}
	if utf8.RuneCountInString(trimmed) > max {
		return fmt.Errorf("%s exceeds %d characters", field, max)
	}
	return nil
}

func validWidgetHref(raw string) bool {
	if raw == "" || len(raw) > 1000 {
		return false
	}
	for _, char := range raw {
		if char < 0x20 || char == 0x7f || char == ' ' {
			return false
		}
	}
	if strings.HasPrefix(raw, "/") {
		return !strings.HasPrefix(raw, "//") && !strings.Contains(raw, "\\")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" && parsed.User == nil
}
