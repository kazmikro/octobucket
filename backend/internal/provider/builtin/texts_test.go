package builtin

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"octobucket/backend/internal/app"
	"octobucket/backend/internal/applock"
	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/jobs"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/objcopy"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/relay"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
	"octobucket/backend/internal/transfer"
)

// backendTexts is where the Qt GUI translates the codes the backend sends.
var backendTexts = filepath.Join("..", "..", "..", "..", "frontend", "qml", "BackendTexts.js")

// swiftBackendTexts is where the macOS client translates them.
var swiftBackendTexts = filepath.Join(
	"..", "..", "..", "..", "macos", "Sources", "Octobucket", "BackendTexts.swift")

var (
	jsFunction    = regexp.MustCompile(`(?m)^function (\w+)\(`)
	swiftFunction = regexp.MustCompile(`static func (\w+)\(`)
	textCase      = regexp.MustCompile(`case "((?:[^"\\]|\\.)*)":`)
)

// cases returns, per function of a texts file, the strings it has a case for:
// those up to the next function.
func cases(t *testing.T, path string, function *regexp.Regexp) map[string][]string {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("os.ReadFile(%s): %v", path, err)
	}
	text := string(src)
	starts := function.FindAllStringSubmatchIndex(text, -1)
	out := make(map[string][]string, len(starts))
	for i, m := range starts {
		end := len(text)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		name := text[m[2]:m[3]]
		for _, c := range textCase.FindAllStringSubmatch(text[m[1]:end], -1) {
			out[name] = append(out[name], c[1])
		}
	}
	return out
}

// detailCodes are the codes of the core and of every kind, provider and
// runtime of the debug registry: the registry collects those, so a new kind
// needs no line here.
func detailCodes(t *testing.T) []string {
	t.Helper()
	details := []string{storage.DetailFeatureUnsupported, source.DetailWritesActive}
	for _, core := range [][]string{
		conn.Problems(), jobs.Problems(), jobs.Details(), objcopy.Problems(), keys.Problems(),
		transfer.Details(), applock.Problems(), relay.Details(),
	} {
		details = append(details, core...)
	}
	reg := DebugRegistry()
	if err := reg.Start(source.Env{}); err != nil {
		t.Fatalf("Registry.Start: %v", err)
	}
	t.Cleanup(func() {
		if err := reg.Close(); err != nil {
			t.Errorf("Registry.Close: %v", err)
		}
	})
	return append(details, reg.Problems()...)
}

// Every code the GUIs show a text for has a case in their BackendTexts (a
// code without one would reach users untranslated or not at all).
func TestBackendTextsCoverEveryCode(t *testing.T) {
	var features, reasons []string
	for _, f := range source.Features() {
		features = append(features, string(f))
	}
	for _, r := range source.Reasons() {
		reasons = append(reasons, string(r))
	}
	statuses := []string{
		string(source.StatusSupported), string(source.StatusPartial), string(source.StatusDisabled),
		string(source.StatusUnsupported), string(source.StatusUnknown),
	}
	var descriptors []string
	for _, d := range DebugRegistry().Descriptors() {
		for _, tx := range d.Texts() {
			descriptors = append(descriptors, tx.Key)
		}
	}
	// The fields that name a key for a grant come in the profile (keyGrants
	// params) and translate as the descriptor's texts do.
	for _, p := range s3Providers(t) {
		if kp := p.Quirks().KeyPrincipals(); kp != nil {
			for _, tx := range (source.Descriptor{Form: kp.Fields()}).Texts() {
				if tx.Key != "" {
					descriptors = append(descriptors, tx.Key)
				}
			}
		}
	}
	details := detailCodes(t)
	// One switch translates them all, so no code may mean two things.
	seen := make(map[string]bool, len(details))
	for _, d := range details {
		if seen[d] {
			t.Errorf("detail %q is used twice, want each code once", d)
		}
		seen[d] = true
	}
	tests := []struct {
		giveFunction string
		wantCases    []string
	}{
		{"featureName", features},
		{"statusText", statuses},
		{"reason", reasons},
		{"providerText", descriptors},
		{"detail", details},
		{"policyTemplateName", s3x.PolicyTemplateIDs()},
		{"keyGrantLevelName", s3kind.KeyGrantLevels()},
		{"connectionWarning", DebugRegistry().WarningCodes()},
		{"startupFailure", app.StartupProblems()},
		{"uploadSkipped", transfer.SkipReasons()},
		{"uploadSkipReason", transfer.SkipReasons()},
		{"downloadSkipped", transfer.DownloadSkipReasons()},
		{"downloadSkipReason", transfer.DownloadSkipReasons()},
		{"jobSkipped", rclone.SkipReasons()},
		{"jobSkipReason", rclone.SkipReasons()},
		{"emptyWarning", s3x.EmptyWarnings()},
		{"versionLock", append(s3x.LockedDetails(), "")},
		{"lockReason", applock.Reasons()},
	}
	files := []struct {
		givePath     string
		giveFunction *regexp.Regexp
	}{
		{backendTexts, jsFunction},
		{swiftBackendTexts, swiftFunction},
	}
	for _, f := range files {
		t.Run(filepath.Base(f.givePath), func(t *testing.T) {
			got := cases(t, f.givePath, f.giveFunction)
			for _, tt := range tests {
				t.Run(tt.giveFunction, func(t *testing.T) {
					have, ok := got[tt.giveFunction]
					if !ok {
						t.Fatalf("no function %s in %s", tt.giveFunction, f.givePath)
					}
					for _, c := range tt.wantCases {
						if !slices.Contains(have, c) {
							t.Errorf("%s %s() has no case %q",
								filepath.Base(f.givePath), tt.giveFunction, c)
						}
					}
				})
			}
		})
	}
}

// The GUI knows no provider by name either: what sets providers apart comes
// from the backend.
func TestFrontendNamesNoProvider(t *testing.T) {
	qml := filepath.Dir(backendTexts)
	swift := filepath.Dir(filepath.Dir(swiftBackendTexts))
	var files []string
	for _, pattern := range []string{
		filepath.Join(qml, "*.qml"), filepath.Join(qml, "*.js"),
		filepath.Join(qml, "forms", "*.qml"), filepath.Join(qml, "forms", "*.js"),
		filepath.Join(swift, "*", "*.swift"),
	} {
		matched, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatalf("filepath.Glob(%s): %v", pattern, err)
		}
		if len(matched) == 0 && !strings.Contains(pattern, "forms") {
			t.Fatalf("filepath.Glob(%s) matched nothing", pattern)
		}
		files = append(files, matched...)
	}
	var quoted []string
	for _, p := range DebugRegistry().Providers() {
		quoted = append(quoted, `"`+p.ID()+`"`, `'`+p.ID()+`'`)
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("os.ReadFile(%s): %v", f, err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			for _, q := range quoted {
				if strings.Contains(line, q) {
					t.Errorf("%s:%d: provider id %s", filepath.Base(f), i+1, q)
				}
			}
		}
	}
}
