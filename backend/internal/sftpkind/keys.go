package sftpkind

import (
	"crypto/x509"
	"errors"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// ParseKey reads a private key in a format OpenSSH writes (OpenSSH, PEM of
// RSA, ECDSA or Ed25519, PKCS #8), decrypting it with passphrase where it
// is encrypted; a passphrase of a key that is not is ignored, as ssh does.
// Its problems are field errors: privateKeyInvalid, passphraseRequired,
// passphraseWrong.
func ParseKey(key, passphrase creds.Secret) (ssh.Signer, error) {
	pem := []byte(key.Reveal())
	signer, err := ssh.ParsePrivateKey(pem)
	var missing *ssh.PassphraseMissingError
	switch {
	case err == nil:
		return signer, nil
	case !errors.As(err, &missing):
		return nil, rpc.Problemf(SecretPrivateKey, ProblemKeyInvalid, "not a private key: %v", err)
	case passphrase.IsEmpty():
		return nil, rpc.Problemf(SecretPassphrase, ProblemPassphraseRequired,
			"the private key is encrypted: enter its passphrase")
	}
	signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(passphrase.Reveal()))
	switch {
	case errors.Is(err, x509.IncorrectPasswordError):
		return nil, rpc.Problemf(SecretPassphrase, ProblemPassphraseWrong,
			"the passphrase does not decrypt the private key")
	case err != nil:
		return nil, rpc.Problemf(SecretPrivateKey, ProblemKeyInvalid, "not a private key: %v", err)
	}
	return signer, nil
}

// NormalizePin keeps the host key of a pin in the form of a line of
// authorized_keys without comment and recomputes its fingerprint; an empty
// value is no pin, one that is not a public key is pinInvalid.
func NormalizePin(pin *source.Pin) (*source.Pin, error) {
	if pin == nil || strings.TrimSpace(pin.Value) == "" {
		return nil, nil
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pin.Value))
	if err != nil {
		return pin, rpc.Problemf(FieldHostKey, source.ProblemPinInvalid,
			"the host key cannot be read: %v", err)
	}
	p := PinOf(key)
	return &p, nil
}

// PinOf is the pin of a host key: the key as authorized_keys has it, and
// its SHA-256 fingerprint as OpenSSH prints it ("SHA256:…").
func PinOf(key ssh.PublicKey) source.Pin {
	return source.Pin{
		Value:       strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))),
		Fingerprint: ssh.FingerprintSHA256(key),
	}
}

// firstUse are the host key algorithms offered to a server whose key is
// not pinned yet, in the order of OpenSSH's client: the key the user is
// asked to trust is the one ssh would have shown them and put into
// known_hosts, the fingerprint the server's administrator is likely to give.
var firstUse = []string{
	ssh.KeyAlgoED25519,
	ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
	ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
}

// HostKeyAlgorithms are the host key algorithms a client offers. With a
// pin, those of the pinned key's type only, so that the server cannot pick
// another key than the pinned one; RSA keys sign with SHA-2 (the SHA-1
// "ssh-rsa" signatures are left out, as OpenSSH does). Without one, or with
// one that cannot be read, those of a first connection.
func HostKeyAlgorithms(pin *source.Pin) []string {
	if pin == nil {
		return slices.Clone(firstUse)
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pin.Value))
	if err != nil {
		return slices.Clone(firstUse)
	}
	if key.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	return []string{key.Type()}
}
