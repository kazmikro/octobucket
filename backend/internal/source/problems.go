package source

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
)

// Problems that kinds share: of settings (field errors) and of connection
// tests (error details).
const (
	ProblemCACertInvalid = "caCertInvalid"
	ProblemRootNotFound  = "rootNotFound"
	ProblemRootNotDir    = "rootNotDirectory"
	// ProblemFieldRequired is a field of the form the provider needs a value
	// of; ProblemChoiceUnknown a value that is none of a field's choices.
	ProblemFieldRequired = "fieldRequired"
	ProblemChoiceUnknown = "choiceUnknown"
)

// Problems of the name of a new folder (field "name" of
// object.checkFolderName and object.createFolder).
const (
	ProblemFolderNameEmpty       = "folderNameEmpty"
	ProblemFolderNameSlash       = "folderNameSlash"
	ProblemFolderNameUnsupported = "folderNameUnsupported"
)

// Problems of the key list of object.list and object.checkList (field
// "list"): no line; more lines than the limit (params max); a line that is a
// star only, which would be the whole bucket.
const (
	ProblemKeyListEmpty      = "keyListEmpty"
	ProblemKeyListTooMany    = "keyListTooMany"
	ProblemKeyListBarePrefix = "keyListBarePrefix"
)

// Problems of a move (copy.check, copy.start): the connection's move
// feature is unsupported; the source bucket has or had versioning, where a
// move cannot remove a source without leaving its history behind.
const (
	ProblemMoveUnsupported = "copyMoveUnsupported"
	ProblemMoveVersioned   = "copyMoveVersioned"
)

// ProblemFolderNotEmpty: the storage deletes only empty folders, and the
// folder is not (object.count's deleteReason, object.delete's detail).
const ProblemFolderNotEmpty = "folderNotEmpty"

// ProblemFolderLinked is the detail of ErrLinkedFolder.
const ProblemFolderLinked = "folderLinked"

func Problems() []string {
	return []string{
		ProblemCACertInvalid, ProblemRootNotFound, ProblemRootNotDir, ProblemRootParent,
		ProblemFieldRequired, ProblemChoiceUnknown, ProblemFolderNameEmpty, ProblemFolderNameSlash, ProblemFolderNameUnsupported,
		ProblemKeyListEmpty, ProblemKeyListTooMany, ProblemKeyListBarePrefix,
		ProblemFolderLinked, ProblemFolderNotEmpty, ProblemMoveUnsupported, ProblemMoveVersioned,
		ProblemIdentityUnknown, ProblemIdentityChanged, ProblemPinInvalid,
		ProblemHostRequired, ProblemHostInvalid, ProblemPortInvalid,
		ProblemSignInRequired, ProblemSignInStale, ProblemSignInDenied, ProblemSignInTimedOut,
		ProblemSignInFailed, ProblemSignInExpired,
	}
}

// ParseCACert parses one or more PEM certificates.
func ParseCACert(pemData string) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	rest := []byte(pemData)
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("invalid certificate: %w", err)
		}
		certs = append(certs, c)
	}
	if len(certs) == 0 {
		return nil, errors.New("no PEM certificate found")
	}
	return certs, nil
}

// ProblemsOwner is a kind, a provider or a runtime that sends codes of its
// own (field problems, error details) that clients translate.
type ProblemsOwner interface {
	Problems() []string
}

// Problems are the codes clients translate that the registry's kinds, its
// providers and its runtimes send, after those every kind shares (the
// package-level Problems): each owner's codes once, in the order of
// registration. A code listed by two owners comes twice.
func (r *Registry) Problems() []string {
	out := Problems()
	owners := make([]any, 0, len(r.kindOrder)+len(r.providers))
	for _, k := range r.kindOrder {
		owners = append(owners, r.kinds[k])
	}
	for _, p := range r.providers {
		owners = append(owners, p)
	}
	for _, kr := range r.Runtimes() {
		owners = append(owners, kr.Runtime)
	}
	for _, o := range owners {
		if po, ok := o.(ProblemsOwner); ok {
			out = append(out, po.Problems()...)
		}
	}
	return out
}
