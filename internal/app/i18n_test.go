package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func flatten(prefix string, value any, out map[string]string) {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			flatten(path, child, out)
		}
	case string:
		out[prefix] = v
	}
}

func loadLocale(t *testing.T, name string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "locales", name))
	if err != nil {
		t.Fatalf("read locale %s: %v", name, err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("parse locale %s: %v", name, err)
	}
	out := map[string]string{}
	flatten("", decoded, out)
	return out
}

func TestLocaleCatalogsStayInSync(t *testing.T) {
	en := loadLocale(t, "en.json")
	fr := loadLocale(t, "fr.json")
	for key, value := range en {
		if strings.TrimSpace(value) == "" {
			t.Errorf("empty English translation for %q", key)
		}
		if _, ok := fr[key]; !ok {
			t.Errorf("missing French translation for %q", key)
		}
	}
	for key, value := range fr {
		if strings.TrimSpace(value) == "" {
			t.Errorf("empty French translation for %q", key)
		}
		if _, ok := en[key]; !ok {
			t.Errorf("extra French translation for %q", key)
		}
	}

	placeholder := regexp.MustCompile(`\{(\w+)\}`)
	for key, enValue := range en {
		frValue, ok := fr[key]
		if !ok {
			continue
		}
		enVars := placeholder.FindAllString(enValue, -1)
		frVars := placeholder.FindAllString(frValue, -1)
		if strings.Join(enVars, ",") != strings.Join(frVars, ",") {
			t.Errorf("placeholder mismatch for %q: en=%v fr=%v", key, enVars, frVars)
		}
	}
}
