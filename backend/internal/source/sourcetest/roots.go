package sourcetest

import (
	"testing"

	"octobucket/backend/internal/source"
)

// RootDraft makes a draft of settings the kind accepts, with the folder its
// connections start in set to root as typed.
type RootDraft func(root string) source.Draft

// RunRoots checks the folder a kind's connections start in as jobs rely on
// it: they compare two folders of one storage by StorageRoot, element by
// element, to refuse a sync into its own source. Every spelling of one
// folder must therefore give the same StorageRoot, in settings as typed
// (saved by an earlier version) and as Normalize leaves them, or be
// refused by Normalize. Every kind whose settings have such a folder runs
// it.
func RunRoots(t *testing.T, k source.Kind, p source.Provider, draft RootDraft) {
	const want = "data/src/archive"
	for _, root := range []string{
		"/data/src/archive",
		"/data/src/archive/",
		"/data//src/./archive",
		"/data/other/../src/archive",
		"/data/src/archive/sub/..",
		"/../data/src/archive",
	} {
		t.Run(root, func(t *testing.T) {
			d := draft(root)
			if got := k.StorageRoot(p, d.Settings); got != want {
				t.Errorf("StorageRoot(as typed) = %q, want %q", got, want)
			}
			if err := k.Normalize(p, &d, source.SecretOptional); err != nil {
				t.Logf("Normalize() = %v", err)
				return
			}
			if got := k.StorageRoot(p, d.Settings); got != want {
				t.Errorf("StorageRoot(normalized) = %q, want %q", got, want)
			}
		})
	}
}
