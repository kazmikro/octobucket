// Package ftpkind is the FTP kind of storage (plain FTP and FTPS): the
// settings of its connections, their form and checks. The protocol itself
// is in ftpx.
package ftpkind

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"path"
	"strconv"
	"strings"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

const KindID source.KindID = "ftp"

// SecretPassword is the password of the user; anonymous logins have none.
const SecretPassword = "password"

// TLS is how a connection is encrypted.
type TLS string

const (
	TLSNone TLS = "none"
	// TLSExplicit upgrades the plain connection with AUTH TLS.
	TLSExplicit TLS = "explicit"
	// TLSImplicit starts with TLS (FTPS, port 990 by default).
	TLSImplicit TLS = "implicit"
)

// Default ports.
const (
	PortFTP  = 21
	PortFTPS = 990
)

// AnonymousUser is the user of a connection without one.
const AnonymousUser = "anonymous"

type Settings struct {
	Host string `json:"host"`
	// Port is 0 in a draft for the default of the encryption.
	Port        int    `json:"port"`
	User        string `json:"user"`
	TLS         TLS    `json:"tls"`
	CACert      string `json:"caCert,omitempty"`
	InsecureTLS bool   `json:"insecureTls,omitempty"`
	// Root is the folder on the server the connection starts in, "" for the
	// one the server logs the user into.
	Root string `json:"root,omitempty"`
}

// Addr is host:port.
func (s Settings) Addr() string { return net.JoinHostPort(s.Host, strconv.Itoa(s.Port)) }

// ProblemTLSUnknown is an encryption that is none of TLS; the problems of
// the server's address are those of every kind (source.NormalizeHost,
// source.CheckPort).
const ProblemTLSUnknown = "tlsModeUnknown"

func Problems() []string { return []string{ProblemTLSUnknown} }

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
	_ source.LoginRootKind   = Kind{}
	_ source.TypedPrefixKind = Kind{}
)

func (Kind) ID() source.KindID { return KindID }

func (Kind) SecretNames() []string { return []string{SecretPassword} }

// Problems are the codes the kind sends, for the test that every code has a
// text in the clients.
func (Kind) Problems() []string { return Problems() }

func (Kind) Describe(source.Provider) source.Form {
	return source.Form{Fields: []source.Field{
		{ID: "host", Type: source.FieldText, Required: true,
			Label: source.Text{Key: "field.ftp.host", Text: "Server"}, Placeholder: "ftp.example.com"},
		{ID: "tls", Type: source.FieldChoice, Default: string(TLSExplicit),
			Label: source.Text{Key: "field.ftp.tls", Text: "Encryption"},
			Choices: []source.Choice{
				{ID: string(TLSExplicit), Label: source.Text{Key: "choice.ftp.tls.explicit",
					Text: "TLS after connecting (explicit FTPS)"}},
				{ID: string(TLSImplicit), Label: source.Text{Key: "choice.ftp.tls.implicit",
					Text: "TLS from the start (implicit FTPS)"}},
				{ID: string(TLSNone), Label: source.Text{Key: "choice.ftp.tls.none",
					Text: "None (plain FTP, password sent in the clear)"}},
			}},
		{ID: "port", Type: source.FieldNumber,
			Label:       source.Text{Key: "field.ftp.port", Text: "Port"},
			Placeholder: "21 / 990"},
		{ID: "user", Type: source.FieldText,
			Label: source.Text{Key: "field.ftp.user", Text: "User"}, Placeholder: AnonymousUser},
		{ID: SecretPassword, Type: source.FieldPassword, Secret: true,
			Label: source.Text{Key: "field.ftp.password", Text: "Password"}},
		{ID: "root", Type: source.FieldText,
			Label:       source.Text{Key: "field.ftp.root", Text: "Folder on the server"},
			Placeholder: "/"},
		{ID: "caCert", Type: source.FieldPEM,
			Label: source.Text{Key: "field.ftp.caCert", Text: "CA certificate (PEM, optional)"}},
		{ID: "insecureTls", Type: source.FieldBool,
			Label: source.Text{Key: "field.ftp.insecureTls",
				Text: "Do not verify the TLS certificate (insecure)"}},
	}}
}

// Normalize trims the settings, fills in the port and user and reports what
// cannot work.
func (Kind) Normalize(_ source.Provider, d *source.Draft, _ source.SecretMode) error {
	s, err := DecodeSettings(d.Settings)
	if err != nil {
		return err
	}
	var problems []error
	if s.Host, err = source.NormalizeHost("host", s.Host); err != nil {
		problems = append(problems, err)
	}
	if s.TLS == "" {
		s.TLS = TLSExplicit
	}
	switch s.TLS {
	case TLSNone, TLSExplicit, TLSImplicit:
	default:
		problems = append(problems, rpc.Problemf("tls", ProblemTLSUnknown, "unknown encryption %q", s.TLS))
	}
	switch {
	case s.Port == 0 && s.TLS == TLSImplicit:
		s.Port = PortFTPS
	case s.Port == 0:
		s.Port = PortFTP
	default:
		if err := source.CheckPort("port", s.Port); err != nil {
			problems = append(problems, err)
		}
	}
	s.User = strings.TrimSpace(s.User)
	if s.User == "" {
		s.User = AnonymousUser
	}
	s.CACert = strings.TrimSpace(s.CACert)
	if s.TLS == TLSNone {
		s.CACert, s.InsecureTLS = "", false
	}
	if s.CACert != "" {
		if _, err := source.ParseCACert(s.CACert); err != nil {
			problems = append(problems, rpc.Problemf("caCert", source.ProblemCACertInvalid, "%v", err))
		}
	}
	if s.Root, err = source.CleanRoot("root", s.Root); err != nil {
		problems = append(problems, err)
	}
	// An empty password is one the user did not type: keep the stored one.
	if v, ok := d.Secrets[SecretPassword]; ok && (v == nil || *v == "") {
		delete(d.Secrets, SecretPassword)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	d.Settings = raw
	return errors.Join(problems...)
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
// user and encryption; connections starting in the folder a user logs into
// are placed in them by the folder the server resolves (LoginRoot).
func (Kind) StorageKey(_ source.Provider, settings json.RawMessage) string {
	s, err := DecodeSettings(settings)
	if err != nil {
		return ""
	}
	return "ftp://" + strings.ToLower(s.Addr())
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
