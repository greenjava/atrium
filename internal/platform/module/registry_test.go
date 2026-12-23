package module

import (
	"strings"
	"testing"
)

func TestRegistryValid(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(Manifest{ID: "orgs", Version: "1"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(Manifest{ID: "identity", Version: "1", Dependencies: []string{"orgs"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(Manifest{ID: "courses", Version: "1", Dependencies: []string{"identity", "orgs"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got := strings.Join(r.IDs(), ","); got != "courses,identity,orgs" {
		t.Fatalf("unexpected sorted IDs: %s", got)
	}
	all := r.All()
	all[0].ID = "changed"
	if r.All()[0].ID != "orgs" {
		t.Fatal("All must return a copy")
	}
}

func TestRegistryRejectsInvalidManifests(t *testing.T) {
	cases := []struct {
		name      string
		manifests []Manifest
		wantErr   string
	}{
		{"empty id", []Manifest{{ID: "", Version: "1"}}, "id must not be empty"},
		{"empty version", []Manifest{{ID: "a", Version: ""}}, "version must not be empty"},
		{"duplicate", []Manifest{{ID: "a", Version: "1"}, {ID: "a", Version: "2"}}, "already registered"},
		{"missing dep", []Manifest{{ID: "a", Version: "1", Dependencies: []string{"b"}}}, "unknown module"},
		{"self dep", []Manifest{{ID: "a", Version: "1", Dependencies: []string{"a"}}}, "depends on itself"},
		{"cycle", []Manifest{
			{ID: "a", Version: "1", Dependencies: []string{"b"}},
			{ID: "b", Version: "1", Dependencies: []string{"a"}},
		}, "cycle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRegistry()
			var err error
			for _, m := range tc.manifests {
				if err = r.Register(m); err != nil {
					break
				}
			}
			if err == nil {
				err = r.Validate()
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got err %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}
