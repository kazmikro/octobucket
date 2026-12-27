package sftpkind

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"golang.org/x/crypto/ssh"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/source/sourcetest"
)

func str(s string) *string { return &s }

// problems lists field/code of the coded field errors of err.
func problems(t *testing.T, err error) []string {
	t.Helper()
	if err == nil {
		return nil
	}
	errs := []error{err}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		errs = j.Unwrap()
	}
	var out []string
	for _, e := range errs {
		var re *rpc.Error
		if !errors.As(e, &re) || re.Data == nil || re.Data.Field == "" {
			t.Fatalf("error = %v, want coded field problems", err)
		}
		out = append(out, re.Data.Field+"/"+re.Data.Detail)
	}
	slices.Sort(out)
	return out
}

func normalize(t *testing.T, s map[string]any, secrets map[string]*string, mode source.SecretMode) (Settings, []string) {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	d := source.Draft{Settings: raw, Secrets: secrets}
	err = Kind{}.Normalize(nil, &d, mode)
	got, derr := DecodeSettings(d.Settings)
	if derr != nil {
		t.Fatalf("DecodeSettings(normalized) = %v", derr)
	}
	return got, problems(t, err)
}

func hostKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestNormalize(t *testing.T) {
	key := hostKey(t)
	line := string(ssh.MarshalAuthorizedKey(key))
	pin := PinOf(key)
	pass := map[string]*string{SecretPassword: str("p")}
	tests := []struct {
		name         string
		give         map[string]any
		giveSecrets  map[string]*string
		giveMode     source.SecretMode
		want         Settings
		wantProblems []string
	}{
		{
			name:        "defaults",
			give:        map[string]any{"host": " sftp.example.com ", "user": " u "},
			giveSecrets: pass,
			want:        Settings{Host: "sftp.example.com", Port: 22, User: "u"},
		},
		{
			name:        "port, root and ipv6",
			give:        map[string]any{"host": "[2001:db8::1]", "port": 2222, "user": "u", "root": "data/x/"},
			giveSecrets: map[string]*string{SecretPrivateKey: str("*")},
			want:        Settings{Host: "2001:db8::1", Port: 2222, User: "u", Root: "/data/x"},
		},
		{
			name:        "the root of the server",
			give:        map[string]any{"host": "h", "user": "u", "root": " / "},
			giveSecrets: pass,
			want:        Settings{Host: "h", Port: 22, User: "u", Root: "/"},
		},
		{
			name:        "a root spelled with dots and slashes",
			give:        map[string]any{"host": "h", "user": "u", "root": `data\x//./y/`},
			giveSecrets: pass,
			want:        Settings{Host: "h", Port: 22, User: "u", Root: "/data/x/y"},
		},
		{
			name:         "a root through a parent folder",
			give:         map[string]any{"host": "h", "user": "u", "root": "/data/other/../src/archive"},
			giveSecrets:  pass,
			wantProblems: []string{"root/rootParentFolder"},
		},
		{
			name:         "a root above the top",
			give:         map[string]any{"host": "h", "user": "u", "root": `..\data`},
			giveSecrets:  pass,
			wantProblems: []string{"root/rootParentFolder"},
		},
		{
			name: "a pin with a comment and a fingerprint of the client's own",
			give: map[string]any{"host": "h", "user": "u",
				"hostKey": map[string]any{"value": line + " comment", "fingerprint": "SHA256:forged"}},
			giveSecrets: pass,
			want:        Settings{Host: "h", Port: 22, User: "u", HostKey: &pin},
		},
		{
			name:        "an empty pin is none",
			give:        map[string]any{"host": "h", "user": "u", "hostKey": map[string]any{"value": " "}},
			giveSecrets: pass,
			want:        Settings{Host: "h", Port: 22, User: "u"},
		},
		{
			name: "problems",
			give: map[string]any{"host": "sftp://h", "port": 70000,
				"hostKey": map[string]any{"value": "ssh-ed25519 not-base64"}},
			wantProblems: []string{"host/hostInvalid", "hostKey/pinInvalid", "password/passwordOrKeyRequired",
				"port/portInvalid", "user/userRequired"},
		},
		{
			name:         "host required",
			give:         map[string]any{"user": "u"},
			giveSecrets:  pass,
			wantProblems: []string{"host/hostRequired"},
		},
		{
			name:         "empty secrets are none",
			give:         map[string]any{"host": "h", "user": "u"},
			giveSecrets:  map[string]*string{SecretPassword: str(""), SecretPrivateKey: nil},
			wantProblems: []string{"password/passwordOrKeyRequired"},
		},
		{
			name:     "an update keeps what is stored",
			give:     map[string]any{"host": "h", "user": "u"},
			giveMode: source.SecretOptional,
			want:     Settings{Host: "h", Port: 22, User: "u"},
		},
		{
			name:         "an update removing both",
			give:         map[string]any{"host": "h", "user": "u"},
			giveSecrets:  map[string]*string{SecretPassword: str(""), SecretPrivateKey: str("")},
			giveMode:     source.SecretOptional,
			wantProblems: []string{"password/passwordOrKeyRequired"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mode := tt.giveMode
			if mode == 0 {
				mode = source.SecretRequired
			}
			got, gotProblems := normalize(t, tt.give, tt.giveSecrets, mode)
			if diff := cmp.Diff(tt.wantProblems, gotProblems); diff != "" {
				t.Fatalf("problems mismatch (-want +got):\n%s", diff)
			}
			if tt.wantProblems != nil {
				return
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("settings mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDecodeSettingsRejectsUnknownFields(t *testing.T) {
	_, err := DecodeSettings(json.RawMessage(`{"host":"h","tls":"none"}`))
	if rpc.AsError(err).Kind() != rpc.KindInvalidParams {
		t.Errorf("DecodeSettings(unknown field) = %v, want invalidParams", err)
	}
}

func TestPinOf(t *testing.T) {
	key := hostKey(t)
	p := PinOf(key)
	if !strings.HasPrefix(p.Value, "ssh-ed25519 AAAA") || strings.Contains(p.Value, "\n") {
		t.Errorf("PinOf().Value = %q, want one authorized_keys line without comment", p.Value)
	}
	// What ssh-keygen -l prints: SHA256: and unpadded base64.
	if !strings.HasPrefix(p.Fingerprint, "SHA256:") || strings.HasSuffix(p.Fingerprint, "=") ||
		len(p.Fingerprint) != len("SHA256:")+43 {
		t.Errorf("PinOf().Fingerprint = %q, want SHA256: and 43 characters", p.Fingerprint)
	}
}

func TestHostKeyAlgorithms(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pinOf := func(k any) *source.Pin {
		t.Helper()
		pub, ok := k.(ssh.PublicKey)
		if !ok {
			var err error
			if pub, err = ssh.NewPublicKey(k); err != nil {
				t.Fatal(err)
			}
		}
		p := PinOf(pub)
		return &p
	}
	tests := []struct {
		name string
		give *source.Pin
		want []string
	}{
		{"no pin", nil, firstUse},
		{"unreadable", &source.Pin{Value: "x"}, firstUse},
		{"ed25519", pinOf(hostKey(t)), []string{"ssh-ed25519"}},
		{"rsa signs with sha-2", pinOf(&rsaKey.PublicKey), []string{"rsa-sha2-512", "rsa-sha2-256"}},
		{"ecdsa", pinOf(&ecKey.PublicKey), []string{"ecdsa-sha2-nistp384"}},
	}
	for _, tt := range tests {
		if diff := cmp.Diff(tt.want, HostKeyAlgorithms(tt.give)); diff != "" {
			t.Errorf("%s: HostKeyAlgorithms() mismatch (-want +got):\n%s", tt.name, diff)
		}
	}
}

// privateKeys are a key in the formats OpenSSH writes, plain and encrypted
// with "secret".
func privateKeys(t *testing.T) map[string]string {
	t.Helper()
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	openssh, err := ssh.MarshalPrivateKey(edKey, "")
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := ssh.MarshalPrivateKeyWithPassphrase(edKey, "", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(edKey)
	if err != nil {
		t.Fatal(err)
	}
	//nolint:staticcheck // the legacy PEM encryption ssh-keygen -m PEM writes
	legacy, err := x509.EncryptPEMBlock(rand.Reader, "RSA PRIVATE KEY",
		x509.MarshalPKCS1PrivateKey(rsaKey), []byte("secret"), x509.PEMCipherAES128)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"openssh":       string(pem.EncodeToMemory(openssh)),
		"openssh-enc":   string(pem.EncodeToMemory(encrypted)),
		"pkcs1":         string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)})),
		"pkcs1-enc":     string(pem.EncodeToMemory(legacy)),
		"pkcs8":         string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})),
		"certificate":   "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
		"not even text": "hello",
	}
}

func TestParseKey(t *testing.T) {
	keys := privateKeys(t)
	tests := []struct {
		giveKey, givePass string
		wantProblem       string
	}{
		{"openssh", "", ""},
		{"openssh", "ignored", ""},
		{"openssh-enc", "secret", ""},
		{"openssh-enc", "", "passphrase/passphraseRequired"},
		{"openssh-enc", "wrong", "passphrase/passphraseWrong"},
		{"pkcs1", "", ""},
		{"pkcs1-enc", "secret", ""},
		{"pkcs1-enc", "", "passphrase/passphraseRequired"},
		{"pkcs1-enc", "wrong", "passphrase/passphraseWrong"},
		{"pkcs8", "", ""},
		{"certificate", "", "privateKey/privateKeyInvalid"},
		{"not even text", "", "privateKey/privateKeyInvalid"},
	}
	for _, tt := range tests {
		t.Run(tt.giveKey+"/"+tt.givePass, func(t *testing.T) {
			signer, err := ParseKey(creds.NewSecret(keys[tt.giveKey]), creds.NewSecret(tt.givePass))
			got := strings.Join(problems(t, err), ",")
			if got != tt.wantProblem || (err == nil) != (signer != nil) {
				t.Errorf("ParseKey() = %v, %v; want problem %q", signer, err, tt.wantProblem)
			}
			if err != nil && strings.Contains(err.Error(), "secret") && tt.givePass == "secret" {
				t.Errorf("ParseKey() error carries the passphrase: %v", err)
			}
		})
	}
}

// CheckSecrets judges what the draft sends alone: a key that needs a
// passphrase the draft does not send may have its passphrase stored.
func TestCheckSecrets(t *testing.T) {
	keys := privateKeys(t)
	tests := []struct {
		name        string
		give        map[string]string
		wantProblem string
	}{
		{"nothing sent", nil, ""},
		{"a password only", map[string]string{SecretPassword: "p"}, ""},
		{"a passphrase only", map[string]string{SecretPassphrase: "p"}, ""},
		{"a plain key", map[string]string{SecretPrivateKey: keys["openssh"]}, ""},
		{"an encrypted key alone", map[string]string{SecretPrivateKey: keys["openssh-enc"]}, ""},
		{"an encrypted key and its passphrase",
			map[string]string{SecretPrivateKey: keys["openssh-enc"], SecretPassphrase: "secret"}, ""},
		{"an encrypted key and a wrong passphrase",
			map[string]string{SecretPrivateKey: keys["openssh-enc"], SecretPassphrase: "nope"},
			"passphrase/passphraseWrong"},
		{"not a key", map[string]string{SecretPrivateKey: keys["certificate"]}, "privateKey/privateKeyInvalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sent := make(map[string]creds.Secret, len(tt.give))
			for k, v := range tt.give {
				sent[k] = creds.NewSecret(v)
			}
			err := Kind{}.CheckSecrets(nil, nil, sent)
			if got := strings.Join(problems(t, err), ","); got != tt.wantProblem {
				t.Errorf("CheckSecrets() = %v, want problem %q", err, tt.wantProblem)
			}
		})
	}
}

func TestStorage(t *testing.T) {
	tests := []struct {
		name        string
		give        Settings
		wantKey     string
		wantLogin   string
		wantRoot    string
		wantSummary string
	}{
		{"login folder", Settings{Host: "SFTP.example.com", Port: 22, User: "u"},
			"sftp://sftp.example.com:22", "~u", "", "u@SFTP.example.com:22"},
		{"another user's login folder", Settings{Host: "h", Port: 22, User: "v"},
			"sftp://h:22", "~v", "", "v@h:22"},
		{"a folder", Settings{Host: "h", Port: 2222, User: "u", Root: "/srv/data"},
			"sftp://h:2222", "", "srv/data", "u@h:2222/srv/data"},
		{"ipv6", Settings{Host: "::1", Port: 22, User: "u", Root: "/"},
			"sftp://[::1]:22", "", "", "u@[::1]:22/"},
		{"a root saved with a parent folder", Settings{Host: "h", Port: 22, User: "u", Root: "/data/other/../src/archive"},
			"sftp://h:22", "", "data/src/archive", "u@h:22/data/other/../src/archive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(tt.give)
			if err != nil {
				t.Fatal(err)
			}
			k := Kind{}
			if got := k.StorageKey(nil, raw); got != tt.wantKey {
				t.Errorf("StorageKey() = %q, want %q", got, tt.wantKey)
			}
			if got := k.LoginRoot(nil, raw); got != tt.wantLogin {
				t.Errorf("LoginRoot() = %q, want %q", got, tt.wantLogin)
			}
			if got := k.StorageRoot(nil, raw); got != tt.wantRoot {
				t.Errorf("StorageRoot() = %q, want %q", got, tt.wantRoot)
			}
			if got := k.Summary(nil, raw); got != tt.wantSummary {
				t.Errorf("Summary() = %q, want %q", got, tt.wantSummary)
			}
		})
	}
}

func TestRoots(t *testing.T) {
	sourcetest.RunRoots(t, Kind{}, nil, func(root string) source.Draft {
		raw, _ := json.Marshal(Settings{Host: "h", Port: 22, User: "u", Root: root})
		return source.Draft{Settings: raw}
	})
}

func TestNormalizePrefix(t *testing.T) {
	if got, err := (Kind{}).NormalizePrefix("/a//b/"); err != nil || got != "a/b" {
		t.Errorf("NormalizePrefix(/a//b/) = %q, %v", got, err)
	}
	if got, err := (Kind{}).NormalizePrefix(`a\b/`); err != nil || got != `a\b` {
		t.Errorf(`NormalizePrefix(a\b/) = %q, %v, want a\b`, got, err)
	}
	if got := (Kind{}).TypedPrefix(`a\b`); got != "a/b" {
		t.Errorf(`TypedPrefix(a\b) = %q, want a/b`, got)
	}
	if _, err := (Kind{}).NormalizePrefix("a/../../x"); !errors.Is(err, source.ErrPathOutside) {
		t.Errorf("NormalizePrefix(outside) = %v, want ErrPathOutside", err)
	}
}

// The form has every secret of the kind, and the problems of the kind are
// on fields of the form.
func TestDescribe(t *testing.T) {
	form := Kind{}.Describe(nil)
	ids := make(map[string]source.Field, len(form.Fields))
	for _, f := range form.Fields {
		ids[f.ID] = f
	}
	for _, name := range (Kind{}).SecretNames() {
		if f, ok := ids[name]; !ok || !f.Secret || f.Clear == nil {
			t.Errorf("field %s = %+v, want a secret that can be removed", name, f)
		}
	}
	if f := ids[SecretPrivateKey]; f.Type != source.FieldPEM || f.FromFile == nil {
		t.Errorf("field %s = %+v, want a pem taken from a file", SecretPrivateKey, f)
	}
	if f := ids[FieldHostKey]; f.Type != source.FieldPin || f.Clear == nil {
		t.Errorf("field %s = %+v, want a pin that can be forgotten", FieldHostKey, f)
	}
}
