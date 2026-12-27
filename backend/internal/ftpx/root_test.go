package ftpx

import (
	"encoding/json"
	"errors"
	"testing"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// A connection saved with ".." in its root, before the settings refused it,
// is refused before anything reaches the server: Files and Remote would
// start where the names lead, the server where its links do.
func TestRootWithParentFolderIsRefused(t *testing.T) {
	p := ftpkind.NewServer("ftpserver-test", source.Info{})
	reg, err := source.NewRegistry([]source.Kind{ftpkind.Kind{}}, p)
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime(reg)
	t.Cleanup(func() { _ = rt.Close() })
	raw, err := json.Marshal(ftpkind.Settings{Host: "127.0.0.1", Port: 1, User: "u",
		TLS: ftpkind.TLSNone, Root: "/data/other/../src/archive"})
	if err != nil {
		t.Fatal(err)
	}
	target := source.Target{Provider: p, Settings: raw,
		Secrets: map[string]creds.Secret{ftpkind.SecretPassword: creds.NewSecret("x")}}
	ctx := t.Context()
	calls := map[string]func() error{
		"Test":        func() error { _, err := rt.Test(ctx, target); return err },
		"Files":       func() error { _, err := rt.Files(ctx, target); return err },
		"ResolveRoot": func() error { _, err := rt.ResolveRoot(ctx, target); return err },
		"Remote":      func() error { _, err := rt.Remote(ctx, target, source.Location{}); return err },
	}
	for name, call := range calls {
		var re *rpc.Error
		if err := call(); !errors.As(err, &re) || re.Data == nil || re.Data.Detail != source.ProblemRootParent {
			t.Errorf("%s(root with ..) = %v, want detail %s", name, err, source.ProblemRootParent)
		}
	}
}
