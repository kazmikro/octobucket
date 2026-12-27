package builtin

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/descriptors from the providers")

// The descriptor is what every client builds the connection form from: a
// change of it is a change of the form, and reviewed as one
// (go test ./internal/provider/builtin -run Golden -update rewrites them).
func TestDescriptorsGolden(t *testing.T) {
	for _, d := range DebugRegistry().Descriptors() {
		t.Run(d.ID, func(t *testing.T) {
			got, err := json.MarshalIndent(d, "", "  ")
			if err != nil {
				t.Fatalf("json.MarshalIndent(%s): %v", d.ID, err)
			}
			got = append(got, '\n')
			path := filepath.Join("testdata", "descriptors", d.ID+".json")
			if *updateGolden {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("os.ReadFile(%s): %v (run with -update to create it)", path, err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("Descriptor(%s) differs from %s (run with -update and review the diff):\n%s",
					d.ID, path, got)
			}
		})
	}
}
