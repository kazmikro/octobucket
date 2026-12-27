package builtin

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// boundaryAllowed are the literals equal to a provider id that are not one.
var boundaryAllowed = map[string]string{
	// The ARN partition of plain S3, which happens to be spelled like the AWS id.
	"s3kind/quirks.go": "aws",
}

// The core must know no provider by name: all a provider differs in lives in
// its package under provider/. This fails on a string literal equal to a
// provider id anywhere else in internal/ (tests and itest excluded).
func TestCoreNamesNoProvider(t *testing.T) {
	ids := make(map[string]bool)
	for _, p := range DebugRegistry().Providers() {
		ids[p.ID()] = true
	}
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	var scanned int
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "provider" || rel == "itest" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		scanned++
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err == nil && ids[s] && boundaryAllowed[rel] != s {
				t.Errorf("%s: provider id %q in the core", fset.Position(lit.Pos()), s)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("filepath.WalkDir(%s): %v", root, err)
	}
	if scanned == 0 {
		t.Fatalf("scanned no Go files in %s", root)
	}
}

// kindIDAllowed are the literals equal to a kind id that the core still has:
// file (relative to backend/), then literal, with the reason.
var kindIDAllowed = map[string]map[string]string{
	"internal/jobs/legacy.go": {"s3": "data migration of jobs.json: the old name of EndpointConnection"},
}

// The core knows no kind by name either: a kind id is a string literal only
// in the kind's own packages and its providers. This fails on a literal equal
// to a kind id in the core (tests and itest excluded) that kindIDAllowed does
// not list, and on an entry that no longer holds.
func TestCoreNamesNoKind(t *testing.T) {
	ids := make(map[string]bool)
	for _, p := range DebugRegistry().Providers() {
		ids[string(p.Kind())] = true
	}
	fset := token.NewFileSet()
	found := make(map[string]map[string]bool)
	var scanned int
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(backendRoot, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(backendRoot, path)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if !isCoreDir(rel) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			scanned++
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil || !ids[s] {
					return true
				}
				if found[rel] == nil {
					found[rel] = make(map[string]bool)
				}
				found[rel][s] = true
				if _, ok := kindIDAllowed[rel][s]; !ok {
					t.Errorf("%s: kind id %q in the core: only the kind's own packages and providers "+
						"name it. Use the registry, or a hook of the kind", fset.Position(lit.Pos()), s)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("filepath.WalkDir(%s): %v", top, err)
		}
	}
	if scanned == 0 {
		t.Fatalf("scanned no Go files in %s", backendRoot)
	}
	for file, lits := range kindIDAllowed {
		for lit := range lits {
			if !found[file][lit] {
				t.Errorf("kindIDAllowed lists %q in %s, but it is gone: delete the entry (the list may only shrink)", lit, file)
			}
		}
	}
}

// isCoreDir is false for the directories where a kind's id may be written.
func isCoreDir(rel string) bool {
	if under(rel, providerDir) || under(rel, itestDir) {
		return false
	}
	return !slices.ContainsFunc(kindFamilies, func(f kindFamily) bool { return f.ownsDir(rel) })
}
