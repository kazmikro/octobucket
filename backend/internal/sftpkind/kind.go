// Package sftpkind is the SFTP kind of storage: the settings of its
// connections, their form and checks, and what the server's host key and
// the user's key are. The protocol itself is in sftpx.
package sftpkind

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"path"
	"strconv"
	"strings"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const KindID source.KindID = "sftp"

// The secrets of a connection: a password, a private key (the text of the
// key file) and the passphrase of an encrypted key. A connection has a
// password, a key or both.
const (
	SecretPassword   = "password"
	SecretPrivateKey = "privateKey"
	SecretPassphrase = "passphrase"
)

// FieldHostKey is the pin field: the host key the connection trusts.
const FieldHostKey = "hostKey"

// DefaultPort is the port of SSH.
const DefaultPort = 22

type Settings struct {
	Host string `json:"host"`
	// Port is 0 in a draft for DefaultPort.
	Port int    `json:"port"`
	User string `json:"user"`
	// Root is the folder on the server the connection starts in, "" for the
	// one the server logs the user into.
	Root string `json:"root,omitempty"`
	// HostKey is the pinned host key, nil until the user trusted one.
	HostKey *source.Pin `json:"hostKey,omitempty"`
}

// Addr is host:port.
func (s Settings) Addr() string { return net.JoinHostPort(s.Host, strconv.Itoa(s.Port)) }

// Problems of the settings and secrets of a connection (field errors).
const (
	ProblemUserRequired       = "userRequired"
	ProblemCredentialRequired = "passwordOrKeyRequired"
	ProblemKeyInvalid         = "privateKeyInvalid"
	ProblemPassphraseRequired = "passphraseRequired"
	ProblemPassphraseWrong    = "passphraseWrong"
)

func Problems() []string {
	return []string{
		ProblemUserRequired, ProblemCredentialRequired, ProblemKeyInvalid,
		ProblemPassphraseRequired, ProblemPassphraseWrong,
	}
}

// DecodeSettings reads the settings of a connection; malformed settings are
// an invalidParams error.
func DecodeSettings(raw json.RawMessage) (Settings, error) {
	var s Settings
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return s, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Settings{}, rpc.InvalidParamsf("settings: %v", err)
	}
	return s, nil
}

type Kind struct{}

var (
	_ source.Kind            = Kind{}
	_ source.SecretsChecker  = Kind{}
	_ source.TypedPrefixKind = Kind{}
	_ source.LoginRootKind   = Kind{}
)

func (Kind) ID() source.KindID { return KindID }

func (Kind) SecretNames() []string {
	return []string{SecretPassword, SecretPrivateKey, SecretPassphrase}
}

// Problems are the codes the kind sends, for the test that every code has a
// text in the clients.
func (Kind) Problems() []string { return Problems() }

func (Kind) Describe(source.Provider) source.Form {
	return source.Form{Fields: []source.Field{
		{ID: "host", Type: source.FieldText, Required: true, Monospace: true,
			Label: source.Text{Key: "field.sftp.host", Text: "Server"}, Placeholder: "sftp.example.com"},
		{ID: "port", Type: source.FieldNumber,
			Label: source.Text{Key: "field.sftp.port", Text: "Port"}, Placeholder: strconv.Itoa(DefaultPort)},
		{ID: "user", Type: source.FieldText, Required: true,
			Label: source.Text{Key: "field.sftp.user", Text: "User"}},
		{ID: SecretPassword, Type: source.FieldPassword, Secret: true,
			Label: source.Text{Key: "field.sftp.password", Text: "Password"},
			Clear: &source.Text{Key: "field.sftp.password.clear", Text: "Remove the stored password"}},
		{ID: SecretPrivateKey, Type: source.FieldPEM, Secret: true,
			Label:       source.Text{Key: "field.sftp.privateKey", Text: "Private key"},
			Placeholder: "-----BEGIN OPENSSH PRIVATE KEY-----",
			FromFile:    &source.Text{Key: "field.sftp.privateKey.fromFile", Text: "From file…"},
			Clear:       &source.Text{Key: "field.sftp.privateKey.clear", Text: "Remove the stored key"}},
		{ID: SecretPassphrase, Type: source.FieldPassword, Secret: true,
			Label: source.Text{Key: "field.sftp.passphrase", Text: "Passphrase of the key"},
			Clear: &source.Text{Key: "field.sftp.passphrase.clear", Text: "Remove the stored passphrase"}},
		{ID: "root", Type: source.FieldText, Monospace: true,
			Label:       source.Text{Key: "field.sftp.root", Text: "Folder on the server"},
			Placeholder: "/"},
		{ID: FieldHostKey, Type: source.FieldPin,
			Label: source.Text{Key: "field.sftp.hostKey", Text: "Host key"},
			Clear: &source.Text{Key: "field.sftp.hostKey.clear", Text: "Forget the host key"}},
	}}
}

// Normalize trims the settings, fills in the port, recomputes the
// fingerprint of the pinned host key and reports what cannot work. The
// values of the secrets are CheckSecrets' (Normalize sees placeholders in
// provider.resolve); here only whether there is a way to log in.
func (Kind) Normalize(_ source.Provider, d *source.Draft, mode source.SecretMode) error {
	s, err := DecodeSettings(d.Settings)
	if err != nil {
		return err
	}
	var problems []error
	if s.Host, err = source.NormalizeHost("host", s.Host); err != nil {
		problems = append(problems, err)
	}
	if s.Port == 0 {
		s.Port = DefaultPort
	} else if err := source.CheckPort("port", s.Port); err != nil {
		problems = append(problems, err)
	}
	s.User = strings.TrimSpace(s.User)
	if s.User == "" {
		problems = append(problems, rpc.Problemf("user", ProblemUserRequired, "user is required"))
	}
	if s.Root, err = source.CleanRoot("root", s.Root); err != nil {
		problems = append(problems, err)
	}
	if s.HostKey, err = NormalizePin(s.HostKey); err != nil {
		problems = append(problems, err)
	}
	if err := credentials(d.Secrets, mode); err != nil {
		problems = append(problems, err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	d.Settings = raw
	return errors.Join(problems...)
}

// credentials reports a draft that leaves the connection no way to log in:
// a new one without a password and a key, or an update removing both. An
// update that sends neither keeps what is stored, which only a test sees.
func credentials(secrets map[string]*string, mode source.SecretMode) error {
	given := func(name string) bool {
		v, ok := secrets[name]
		return ok && v != nil && *v != ""
	}
	removed := func(name string) bool {
		v, ok := secrets[name]
		return ok && v != nil && *v == ""
	}
	none := !given(SecretPassword) && !given(SecretPrivateKey)
	if (mode == source.SecretRequired && none) ||
		(removed(SecretPassword) && removed(SecretPrivateKey)) {
		return credentialProblem()
	}
	return nil
}

func credentialProblem() error {
	return rpc.Problemf(SecretPassword, ProblemCredentialRequired, "enter a password or a private key")
}

// CheckSecrets parses a private key the draft sends, with the passphrase it
// sends. What needs a stored secret as well (a passphrase sent for a stored
// key, an encrypted key sent while its passphrase is stored) is checked by
// the test of the connection, with the same codes.
func (Kind) CheckSecrets(_ source.Provider, _ json.RawMessage, sent map[string]creds.Secret) error {
	key, ok := sent[SecretPrivateKey]
	if !ok {
		return nil
	}
	if _, err := ParseKey(key, sent[SecretPassphrase]); err != nil &&
		rpc.AsError(err).Data.Detail != ProblemPassphraseRequired {
		return err
	}
	return nil
}

// Summary is user@host:port with the folder.
func (Kind) Summary(_ source.Provider, settings json.RawMessage) string {
	s, err := DecodeSettings(settings)
	if err != nil || s.Host == "" {
		return ""
	}
	return s.User + "@" + s.Addr() + s.Root
}

// StorageKey: the same server and port hold the same files whatever the
// user; connections starting in the folder a user logs into are placed in
// them by the folder the server resolves (LoginRoot).
func (Kind) StorageKey(_ source.Provider, settings json.RawMessage) string {
	s, err := DecodeSettings(settings)
	if err != nil {
		return ""
	}
	return "sftp://" + strings.ToLower(s.Addr())
}

// LoginRoot: the folder a user logs into is the user's own (a home folder,
// a chroot).
func (Kind) LoginRoot(_ source.Provider, settings json.RawMessage) string {
	s, err := DecodeSettings(settings)
	if err != nil || s.Root != "" {
		return ""
	}
	return "~" + s.User
}

func (Kind) StorageRoot(_ source.Provider, settings json.RawMessage) string {
	s, err := DecodeSettings(settings)
	if err != nil {
		return ""
	}
	root, err := source.CleanRoot("root", s.Root)
	if err != nil {
		// A root saved before ".." was refused. The runtime refuses the
		// connection; a job is still checked by where the names lead.
		root = path.Clean("/" + s.Root)
	}
	return strings.Trim(root, "/")
}

func (Kind) NormalizePrefix(prefix string) (string, error) { return source.CleanPath(prefix) }

func (Kind) TypedPrefix(text string) string { return source.TypedPath(text) }
