package timer_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestLayerDependencyDirection(t *testing.T) {
	const module = "example.com/ddd/timer"
	err := filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "test" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		relative, err := filepath.Rel("..", path)
		if err != nil {
			return err
		}
		layer := strings.Split(filepath.ToSlash(relative), "/")[0]
		if layer != "domain" && layer != "application" && layer != "infrastructure" && layer != "presentation" {
			t.Errorf("%s has no defined layer", path)
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			allowed := !strings.Contains(strings.Split(importPath, "/")[0], ".")
			switch layer {
			case "application":
				allowed = allowed || importPath == module+"/domain"
			case "presentation":
				allowed = allowed || importPath == module+"/application"
			case "infrastructure":
				allowed = !strings.HasPrefix(importPath, module) ||
					importPath == module+"/application" || importPath == module+"/domain" ||
					strings.HasPrefix(importPath, module+"/infrastructure/")
			}
			if !allowed {
				t.Errorf("%s imports %s against the %s layer boundary", path, importPath, layer)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
