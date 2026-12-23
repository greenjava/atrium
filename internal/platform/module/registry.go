// Package module provides the module manifest registry used to enforce a
// consistent modular monolith structure.
package module

import (
	"fmt"
	"sort"
)

// Manifest describes a feature module.
type Manifest struct {
	ID           string   `json:"id"`
	Version      string   `json:"version"`
	Description  string   `json:"description"`
	Dependencies []string `json:"dependencies,omitempty"`
}

// Registry stores module manifests in registration order.
type Registry struct {
	manifests []Manifest
	byID      map[string]Manifest
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{byID: map[string]Manifest{}}
}

// Register adds a manifest and rejects duplicates and invalid values.
func (r *Registry) Register(m Manifest) error {
	if m.ID == "" {
		return fmt.Errorf("module id must not be empty")
	}
	if m.Version == "" {
		return fmt.Errorf("module %q version must not be empty", m.ID)
	}
	if _, exists := r.byID[m.ID]; exists {
		return fmt.Errorf("module %q already registered", m.ID)
	}
	r.manifests = append(r.manifests, m)
	r.byID[m.ID] = m
	return nil
}

// Validate checks dependencies exist and that the graph is acyclic.
func (r *Registry) Validate() error {
	for _, m := range r.manifests {
		for _, dep := range m.Dependencies {
			if dep == m.ID {
				return fmt.Errorf("module %q depends on itself", m.ID)
			}
			if _, ok := r.byID[dep]; !ok {
				return fmt.Errorf("module %q depends on unknown module %q", m.ID, dep)
			}
		}
	}

	const (
		unvisited = iota
		visiting
		visited
	)
	state := map[string]int{}
	var visit func(id string, path []string) error
	visit = func(id string, path []string) error {
		switch state[id] {
		case visiting:
			return fmt.Errorf("dependency cycle detected involving module %q", id)
		case visited:
			return nil
		}
		state[id] = visiting
		m := r.byID[id]
		for _, dep := range m.Dependencies {
			if err := visit(dep, append(path, id)); err != nil {
				return err
			}
		}
		state[id] = visited
		return nil
	}
	for _, m := range r.manifests {
		if err := visit(m.ID, nil); err != nil {
			return err
		}
	}
	return nil
}

// All returns a copy of registered manifests in registration order.
func (r *Registry) All() []Manifest {
	out := make([]Manifest, len(r.manifests))
	copy(out, r.manifests)
	return out
}

// IDs returns the registered module IDs sorted alphabetically.
func (r *Registry) IDs() []string {
	ids := make([]string, 0, len(r.byID))
	for id := range r.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
