package s3kind

import "octobucket/backend/internal/source"

// KeyPrincipals is how a provider's bucket policies name one of its access
// keys (Quirks.KeyPrincipals): the fields a client asks for, and the
// principal they make.
type KeyPrincipals interface {
	// Fields are the inputs that name a key; their values come back by
	// field id.
	Fields() []source.Field
	// Principal is the AWS principal of the key the values name, or the
	// problem with them.
	Principal(values map[string]string) (string, KeyGrantProblem)
	// Parse gives the values of a principal Principal makes; false for any
	// other principal.
	Parse(principal string) (map[string]string, bool)
}

// KeyGrantProblem is what is wrong with the values of a key: the field and
// the code; no code when there is no problem.
type KeyGrantProblem struct {
	Field string
	Code  string
}

// Access levels of a key grant, translated by the client.
const (
	KeyGrantRead      = "read"
	KeyGrantReadWrite = "readWrite"
)

func KeyGrantLevels() []string { return []string{KeyGrantRead, KeyGrantReadWrite} }

// Codes of KeyGrantProblem.
const (
	KeyGrantFieldRequired = "keyGrantFieldRequired"
	KeyGrantFieldFormat   = "keyGrantFieldFormat"
)

func KeyGrantProblems() []string {
	return []string{KeyGrantFieldRequired, KeyGrantFieldFormat}
}

// KeyGrantsFeature is the keyGrants entry of a provider's matrix.
func KeyGrantsFeature(q Quirks) source.Feature {
	if q.KeyPrincipals() == nil {
		return source.Feature{ID: source.FeatureKeyGrants, Status: source.StatusUnsupported,
			Reason: source.ReasonKeyGrantsNotByKey}
	}
	return source.Feature{ID: source.FeatureKeyGrants, Status: source.StatusSupported}
}
