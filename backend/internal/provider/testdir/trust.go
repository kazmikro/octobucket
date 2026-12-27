package testdir

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// The server identity of testtrust: a file in the root, made on the first
// check, holding a value in the shape of an SSH public key line. Replacing
// the file is the server presenting another key.
const (
	identityFile   = ".octo-identity"
	identityPrefix = "testtrust-ed25519 "
	// FieldHostKey is the pin field of testtrust.
	FieldHostKey = "hostKey"
)

// TrustID is the provider whose connections pin the identity of their
// folder before anything reaches it.
const TrustID = "testtrust"

// NewTrust returns the provider with the browser, transfers and sync of
// testpaths and a pin: trust on first use, checked without a server.
func NewTrust() source.Provider {
	return provider{id: TrustID, paths: true, trust: true, info: source.Info{
		Name: source.Text{Key: "provider.testtrust.name", Text: "Test folder with an identity"},
		Hint: source.Text{Key: "provider.testtrust.hint",
			Text: "A local folder whose identity is trusted on first use (debug only)"},
		Badge: "TT",
	}}
}

func hostKeyField() source.Field {
	return source.Field{ID: FieldHostKey, Type: source.FieldPin,
		Label: source.Text{Key: "field.testtrust.hostKey", Text: "Server identity"},
		Clear: &source.Text{Key: "field.testtrust.hostKey.clear", Text: "Forget the identity"}}
}

// normalizePin keeps the value of a pin and recomputes its fingerprint; an
// empty value is no pin.
func normalizePin(pin *source.Pin) (*source.Pin, error) {
	if pin == nil {
		return nil, nil
	}
	v := strings.TrimSpace(pin.Value)
	if v == "" {
		return nil, nil
	}
	fp, err := fingerprint(v)
	if err != nil {
		return pin, rpc.Problemf(FieldHostKey, source.ProblemPinInvalid, "the identity cannot be read: %v", err)
	}
	return &source.Pin{Value: v, Fingerprint: fp}, nil
}

func fingerprint(value string) (string, error) {
	key, ok := strings.CutPrefix(value, identityPrefix)
	if !ok {
		return "", errors.New("not a testtrust identity")
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]), nil
}

// checkIdentity is what a client of a real server does on connecting:
// compare the identity it presents with the pin, before anything else.
func checkIdentity(s Settings) error {
	value, err := presented(s.Root)
	if err != nil {
		return rpc.Errorf(rpc.KindNetwork, "read the identity of %s: %v", s.Root, err)
	}
	fp, err := fingerprint(value)
	if err != nil {
		return rpc.Errorf(rpc.KindNetwork, "the folder presents an identity that cannot be read: %v", err)
	}
	return source.CheckPin(FieldHostKey, s.HostKey, source.Pin{Value: value, Fingerprint: fp})
}

// presented reads the identity of the folder, making one the first time.
func presented(root string) (string, error) {
	path := filepath.Join(root, identityFile)
	data, err := os.ReadFile(path)
	if err == nil {
		return strings.TrimSpace(string(data)), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	value := identityPrefix + base64.StdEncoding.EncodeToString(key)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return presented(root)
	}
	if err != nil {
		return "", err
	}
	_, werr := fmt.Fprintln(f, value)
	if err := errors.Join(werr, f.Close()); err != nil {
		return "", err
	}
	return value, nil
}
