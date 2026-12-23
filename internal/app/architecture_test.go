package app

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePrefix = "github.com/jwaechter/atrium/internal/"

// TestModuleImportBoundaries enforces the modular monolith boundaries:
// modules never import each other, platform packages never import modules or
// app, and modules never import the app wiring.
func TestModuleImportBoundaries(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()

	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(filepath.Join(root, "internal"), path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Errorf("parse %s: %v", rel, err)
			return nil
		}
		for _, imp := range file.Imports {
			importPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Errorf("%s: invalid import %s", rel, imp.Path.Value)
				continue
			}
			if !strings.HasPrefix(importPath, modulePrefix) {
				continue
			}
			target := strings.TrimPrefix(importPath, modulePrefix)
			switch {
			case strings.HasPrefix(rel, "modules/"):
				module := strings.Split(rel, "/")[1]
				if strings.HasPrefix(target, "modules/") {
					targetModule := strings.Split(target, "/")[1]
					if targetModule != module {
						t.Errorf("module %q imports module %q in %s", module, targetModule, rel)
					}
				}
				if target == "app" {
					t.Errorf("module %q imports app in %s", module, rel)
				}
			case strings.HasPrefix(rel, "platform/"):
				if strings.HasPrefix(target, "modules/") || target == "app" || strings.HasPrefix(target, "cmd/") {
					t.Errorf("platform package %s imports %s", rel, target)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal: %v", err)
	}
}
