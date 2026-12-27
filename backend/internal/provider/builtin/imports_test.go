package builtin

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"octobucket/backend/internal/source"
)

const modulePath = "octobucket/backend/"

// backendRoot is backend/, relative to this package. Packages are named
// relative to it: "internal/app", "cmd/octod".
var backendRoot = filepath.Join("..", "..", "..")

// kindFamilies is every kind of storage with the packages it consists of and
// the protocol libraries it is built on. A new kind is one line here.
var kindFamilies = []kindFamily{
	{name: "s3", dirs: []string{"internal/s3kind", "internal/s3x"}, libraries: []string{"github.com/aws"}},
	{name: "ftp", dirs: []string{"internal/ftpkind", "internal/ftpx"}, libraries: []string{"github.com/jlaffaye/ftp"}},
	{name: "sftp", dirs: []string{"internal/sftpkind", "internal/sftpx"},
		libraries: []string{"github.com/pkg/sftp", "golang.org/x/crypto/ssh"}},
}

type kindFamily struct {
	name      string
	dirs      []string
	libraries []string
}

const (
	providerDir  = "internal/provider"
	builtinDir   = "internal/provider/builtin"
	itestDir     = "internal/itest"
	octodCommand = "cmd/octod"
)

// importAllowlist is the debt: the core packages that still import a kind or
// its library, to be paid off stage by stage. The imported side is the
// package ("internal/s3x") or, for a library, its root ("github.com/aws").
// The list may only shrink: the test fails on an entry that no longer holds.
// It is empty since the core lost its last import of S3 (S6).
var importAllowlist = map[string][]string{}

func under(path, dir string) bool { return path == dir || strings.HasPrefix(path, dir+"/") }

func (f kindFamily) ownsDir(path string) bool {
	return slices.ContainsFunc(f.dirs, func(d string) bool { return under(path, d) })
}

func (f kindFamily) library(imp string) (string, bool) {
	for _, l := range f.libraries {
		if under(imp, l) {
			return l, true
		}
	}
	return "", false
}

func providerID(pkg string) (string, bool) {
	if !strings.HasPrefix(pkg, providerDir+"/") {
		return "", false
	}
	id, _, _ := strings.Cut(strings.TrimPrefix(pkg, providerDir+"/"), "/")
	return id, true
}

// forbiddenImport names what pkg may not import in imp, or "" when it may.
// Names are as in importAllowlist.
func forbiddenImport(pkg, imp string) string {
	if under(pkg, itestDir) {
		return ""
	}
	rel, inModule := strings.CutPrefix(imp, modulePath)
	for _, f := range kindFamilies {
		if f.ownsDir(pkg) {
			return foreignKind(f, rel, imp, inModule)
		}
	}
	if id, ok := providerID(pkg); ok {
		if otherID, isProvider := providerID(rel); isProvider && inModule && otherID != id && id != "builtin" {
			return providerPackage(rel)
		}
		return ""
	}
	return forbiddenInCore(pkg, rel, imp, inModule)
}

func foreignKind(own kindFamily, rel, imp string, inModule bool) string {
	for _, f := range kindFamilies {
		if f.name == own.name {
			continue
		}
		if lib, ok := f.library(imp); ok {
			return lib
		}
		if inModule && f.ownsDir(rel) {
			return kindPackage(f, rel)
		}
	}
	return ""
}

func forbiddenInCore(pkg, rel, imp string, inModule bool) string {
	for _, f := range kindFamilies {
		if lib, ok := f.library(imp); ok {
			return lib
		}
		if inModule && f.ownsDir(rel) {
			return kindPackage(f, rel)
		}
	}
	if inModule && under(rel, providerDir) {
		if pkg == octodCommand && rel == builtinDir {
			return ""
		}
		return providerPackage(rel)
	}
	return ""
}

func kindPackage(f kindFamily, rel string) string {
	for _, d := range f.dirs {
		if under(rel, d) {
			return d
		}
	}
	return rel
}

func providerPackage(rel string) string {
	id, _ := providerID(rel)
	return providerDir + "/" + id
}

// packageImports returns, for every package under backend/internal and
// backend/cmd, the packages and libraries its non-test files import.
func packageImports(t *testing.T) map[string][]string {
	t.Helper()
	fset := token.NewFileSet()
	out := make(map[string][]string)
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(backendRoot, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "testdata" {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(backendRoot, filepath.Dir(path))
			pkg := filepath.ToSlash(rel)
			for _, spec := range f.Imports {
				imp, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				out[pkg] = append(out[pkg], imp)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("filepath.WalkDir(%s): %v", top, err)
		}
	}
	if len(out) == 0 {
		t.Fatalf("scanned no Go files in %s", backendRoot)
	}
	return out
}

// The core works with kinds only through source.*: it imports no kind
// package, no provider package (but cmd/octod: provider/builtin) and no
// protocol library; kinds do not import each other or each other's library;
// a provider does not import another provider (builtin imports them all).
// What the core still imports is listed in importAllowlist.
func TestImportGraph(t *testing.T) {
	got := make(map[string]map[string]bool)
	for pkg, imps := range packageImports(t) {
		for _, imp := range imps {
			if name := forbiddenImport(pkg, imp); name != "" {
				if got[pkg] == nil {
					got[pkg] = make(map[string]bool)
				}
				got[pkg][name] = true
			}
		}
	}
	want := make(map[string]map[string]bool, len(importAllowlist))
	for pkg, names := range importAllowlist {
		want[pkg] = make(map[string]bool, len(names))
		for _, n := range names {
			want[pkg][n] = true
		}
	}
	for _, pkg := range sortedKeys(got) {
		for _, name := range sortedKeys(got[pkg]) {
			if !want[pkg][name] {
				t.Errorf("%s imports %s, which it must not: the core works with storage kinds only through source.*, "+
					"kinds and providers do not import each other. Remove the import (put the code into the kind "+
					"package or behind an interface of source). Do not add it to importAllowlist", pkg, name)
			}
		}
	}
	for _, pkg := range sortedKeys(want) {
		for _, name := range sortedKeys(want[pkg]) {
			if !got[pkg][name] {
				t.Errorf("importAllowlist lists %s -> %s, but that import is gone: delete the entry "+
					"(the list may only shrink)", pkg, name)
			}
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Every kind the registry offers lives in a package of kindFamilies (or in
// provider/, like the test kind testdir), so that TestImportGraph sees it.
func TestKindFamiliesCoverRegisteredKinds(t *testing.T) {
	reg := DebugRegistry()
	if err := reg.Start(source.Env{}); err != nil {
		t.Fatalf("Start(): %v", err)
	}
	for _, p := range reg.Providers() {
		id := p.Kind()
		k, _ := reg.Kind(id)
		types := map[string]reflect.Type{"Kind": reflect.TypeOf(k)}
		if rt, ok := reg.Runtime(id); ok {
			types["Runtime"] = reflect.TypeOf(rt)
		}
		for what, typ := range types {
			if typ.Kind() == reflect.Pointer {
				typ = typ.Elem()
			}
			pkg := strings.TrimPrefix(typ.PkgPath(), modulePath)
			if under(pkg, providerDir) || slices.ContainsFunc(kindFamilies, func(f kindFamily) bool { return f.ownsDir(pkg) }) {
				continue
			}
			t.Errorf("kind %q: its %s is %s.%s: add the package to kindFamilies in imports_test.go",
				what, id, pkg, typ.Name())
		}
	}
}
