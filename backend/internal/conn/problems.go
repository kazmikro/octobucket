package conn

import (
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// Problems of the parts of a connection every kind has; the kinds report
// those of their settings.
const (
	ProblemNameRequired    = "connectionNameRequired"
	ProblemUnknownProvider = "providerUnknown"
)

// Problems of a file a secret is taken from (Draft.Files), on the field of
// the secret: params.path is the file, params.max the limit in bytes.
const (
	ProblemFileNotReadable = "fileNotReadable"
	ProblemFileTooLarge    = "fileTooLarge"
	ProblemFileEmpty       = "fileEmpty"
)

// DetailSecretsLeft is connection.delete of a connection that is removed,
// while its secrets could not be removed from the keyring.
const DetailSecretsLeft = "connectionSecretsLeft"

// MaxSecretFile is the size of the largest file a secret is taken from.
const MaxSecretFile = 64 << 10

func Problems() []string {
	return []string{
		ProblemNameRequired, ProblemUnknownProvider,
		ProblemFileNotReadable, ProblemFileTooLarge, ProblemFileEmpty, DetailSecretsLeft,
		ProblemWarningUnacknowledged,
	}
}

// ProblemWarningUnacknowledged: saving settings with a warning that needs
// the user's acknowledgement (source.Warning.NeedsAck) the draft does not
// give; params.warning is its code.
const ProblemWarningUnacknowledged = "warningUnacknowledged"

// checkAcknowledged refuses a normalized draft whose warnings need an
// acknowledgement it does not give.
func (m *Manager) checkAcknowledged(in Input) error {
	p, ok := m.providers.Provider(in.Provider)
	if !ok {
		return nil
	}
	missing := source.Unacknowledged(m.providers.Warnings(p, in.Settings), in.Acknowledged)
	if len(missing) == 0 {
		return nil
	}
	w := missing[0]
	return rpc.Problemf(w.Field, ProblemWarningUnacknowledged,
		"saving needs the acknowledgement of %s", w.Code).
		WithParams(map[string]any{"warning": w.Code})
}

// secretValues says what the secrets of a draft are.
type secretValues int

const (
	// realValues: the secrets are their values (create, update, test).
	realValues secretValues = iota + 1
	// presenceOnly: they only say which secrets are there (provider.resolve,
	// where clients send no values).
	presenceOnly
)

// filePlaceholder stands for the content of a file Resolve does not read,
// and for a secret of a sign-in.
const filePlaceholder = "*"

// Normalize checks a draft whose secrets are their values and fills in what
// follows from its provider: the secrets taken from files are read into it,
// and a kind that checks the values of its secrets (source.SecretsChecker)
// checks them. It reports all problems it finds, joined (see rpc.Problemf);
// the draft is normalized as far as it could be.
func (m *Manager) Normalize(in *Input, mode source.SecretMode) error {
	return m.normalize(in, mode, realValues)
}

// Resolve is Normalize for a draft whose secrets only say which are there:
// the files of secrets are checked to be readable, not read.
func (m *Manager) Resolve(in *Input, mode source.SecretMode) error {
	return m.normalize(in, mode, presenceOnly)
}

func (m *Manager) normalize(in *Input, mode source.SecretMode, values secretValues) error {
	in.Name = strings.TrimSpace(in.Name)
	p, ok := m.providers.Provider(in.Provider)
	if !ok {
		return rpc.Problemf("provider", ProblemUnknownProvider, "unknown provider %q", in.Provider)
	}
	k, _ := m.providers.Kind(p.Kind())
	for name := range in.Secrets {
		if !slices.Contains(k.SecretNames(), name) {
			return rpc.InvalidParamsf("unknown secret %q", name)
		}
	}
	var problems []error
	if in.Name == "" {
		problems = append(problems, rpc.Problemf("name", ProblemNameRequired, "name is required"))
	}
	add := func(err error) error {
		if err != nil && !isProblems(err) {
			return err
		}
		if err != nil {
			problems = append(problems, err)
		}
		return nil
	}
	if err := add(m.takeFiles(p, in, values)); err != nil {
		return err
	}
	if err := add(m.takeSignIn(p, in, values)); err != nil {
		return err
	}
	if err := add(k.Normalize(p, in, mode)); err != nil {
		return err
	}
	if c, ok := k.(source.SecretsChecker); ok && values == realValues {
		if err := add(c.CheckSecrets(p, in.Settings, sentSecrets(in.Secrets))); err != nil {
			return err
		}
	}
	return errors.Join(problems...)
}

// takeFiles puts the secrets of in.Files into in.Secrets (only a
// placeholder for presenceOnly) and empties in.Files. A file is taken only
// for a secret field of the form with FromFile, and not with a value of the
// secret in the same draft.
func (m *Manager) takeFiles(p source.Provider, in *Input, values secretValues) error {
	if len(in.Files) == 0 {
		return nil
	}
	d, _ := m.providers.Descriptor(p.ID())
	secrets := maps.Clone(in.Secrets)
	if secrets == nil {
		secrets = make(map[string]*string, len(in.Files))
	}
	var problems []error
	for _, name := range slices.Sorted(maps.Keys(in.Files)) {
		path := in.Files[name]
		if !slices.ContainsFunc(d.Form, func(f source.Field) bool {
			return f.ID == name && f.Secret && f.FromFile != nil
		}) {
			return rpc.InvalidParamsf("secret %q cannot be taken from a file", name)
		}
		if secrets[name] != nil {
			return rpc.InvalidParamsf("secret %q is both sent and taken from a file", name)
		}
		if !filepath.IsAbs(path) {
			return rpc.InvalidParamsf("the file of secret %q is not an absolute path", name)
		}
		content, err := readSecretFile(name, path, values)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		secrets[name] = &content
	}
	in.Secrets, in.Files = secrets, nil
	return errors.Join(problems...)
}

// takeSignIn puts the secrets and settings of the sign-in a draft refers to
// into it (only placeholders of the secrets for presenceOnly); the kind
// then sees a draft with a token like any other. A sign-in that is gone or
// of another provider is a problem of the sign-in field.
func (m *Manager) takeSignIn(p source.Provider, in *Input, values secretValues) error {
	if in.SignIn == "" {
		return nil
	}
	d, _ := m.providers.Descriptor(p.ID())
	i := slices.IndexFunc(d.Form, func(f source.Field) bool { return f.Type == source.FieldSignIn })
	if i < 0 {
		return rpc.InvalidParamsf("provider %s has no sign-in", p.ID())
	}
	field := d.Form[i].ID
	var g source.Grant
	ok := false
	if m.grants != nil {
		g, ok = m.grants.Grant(in.SignIn, p.ID())
	}
	if !ok {
		return rpc.Problemf(field, source.ProblemSignInStale, "sign-in %s is not known (any more)", in.SignIn)
	}
	secrets := maps.Clone(in.Secrets)
	if secrets == nil {
		secrets = make(map[string]*string, len(g.Secrets))
	}
	for name, v := range g.Secrets {
		if !slices.Contains(m.kindSecretNames(p), name) {
			return rpc.Errorf(rpc.KindInternal, "the sign-in gives an unknown secret %q", name)
		}
		value := v.Reveal()
		if values == presenceOnly {
			value = filePlaceholder
		}
		secrets[name] = &value
	}
	settings, err := source.WithTopSettings(in.Settings, g.Settings)
	if err != nil {
		return rpc.InvalidParamsf("%v", err)
	}
	in.Secrets, in.Settings = secrets, settings
	return nil
}

func (m *Manager) kindSecretNames(p source.Provider) []string {
	k, _ := m.providers.Kind(p.Kind())
	return k.SecretNames()
}

// readSecretFile reads a regular file of at most MaxSecretFile bytes, or
// for presenceOnly only checks that it can be read.
func readSecretFile(field, path string, values secretValues) (string, error) {
	notReadable := rpc.Problemf(field, ProblemFileNotReadable, "cannot read %s", path).
		WithParams(map[string]any{"path": path})
	tooLarge := rpc.Problemf(field, ProblemFileTooLarge, "%s is larger than %d bytes", path, MaxSecretFile).
		WithParams(map[string]any{"path": path, "max": MaxSecretFile})
	empty := rpc.Problemf(field, ProblemFileEmpty, "%s is empty", path).
		WithParams(map[string]any{"path": path})
	fi, err := os.Stat(path)
	switch {
	case err != nil, !fi.Mode().IsRegular():
		return "", notReadable
	case fi.Size() > MaxSecretFile:
		return "", tooLarge
	case fi.Size() == 0:
		return "", empty
	}
	f, err := os.Open(path)
	if err != nil {
		return "", notReadable
	}
	defer f.Close()
	if values == presenceOnly {
		return filePlaceholder, nil
	}
	// The file may have grown since the Stat.
	data, err := io.ReadAll(io.LimitReader(f, MaxSecretFile+1))
	switch {
	case err != nil:
		return "", notReadable
	case len(data) > MaxSecretFile:
		return "", tooLarge
	case len(data) == 0:
		return "", empty
	}
	return string(data), nil
}

// sentSecrets are the values a draft sends (not those it keeps or removes).
func sentSecrets(in map[string]*string) map[string]creds.Secret {
	out := make(map[string]creds.Secret, len(in))
	for name, v := range in {
		if v != nil && *v != "" {
			out[name] = creds.NewSecret(*v)
		}
	}
	return out
}

// isProblems reports whether err consists of coded field errors only.
func isProblems(err error) bool {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range j.Unwrap() {
			if !isProblems(e) {
				return false
			}
		}
		return true
	}
	var re *rpc.Error
	return errors.As(err, &re) && re.Data != nil && re.Data.Field != ""
}

// FieldErrors flattens what Normalize returned into its field errors; ok is
// false when err is something else.
func FieldErrors(err error) (problems []*rpc.Error, ok bool) {
	if err == nil {
		return nil, true
	}
	if !isProblems(err) {
		return nil, false
	}
	var walk func(error)
	walk = func(e error) {
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, x := range j.Unwrap() {
				walk(x)
			}
			return
		}
		var re *rpc.Error
		if errors.As(e, &re) {
			problems = append(problems, re)
		}
	}
	walk(err)
	return problems, true
}

// first returns the first problem of what Normalize returned, so a create
// or update fails with one error of its own.
func first(err error) error {
	if problems, ok := FieldErrors(err); ok && len(problems) > 0 {
		return problems[0]
	}
	return err
}
