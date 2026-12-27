package s3kind

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"octobucket/backend/internal/source"
)

const maxKeyBytes = 1024

// rclone's s3 encoding writes control characters as their symbols
// (U+2400–U+2421) and marks a literal symbol with this quote; a name with
// either does not reach S3 unchanged.
const rcloneQuote = '‛'

// NormalizePrefix keeps a key prefix byte for byte: it is literal in S3
// ("a\b" is not "a/b"). It only drops the one trailing "/" of a folder, and
// refuses what rclone cleans or encodes in a remote's path, which would
// make a job work on other objects: a leading "/", empty, "." and ".."
// elements, control characters and rclone's own escape characters.
func (Kind) NormalizePrefix(prefix string) (string, error) {
	if prefix == "" {
		return "", nil
	}
	p := strings.TrimSuffix(prefix, "/")
	if len(p)+1 > maxKeyBytes || !utf8.ValidString(p) {
		return "", source.ErrPrefixUnsupported
	}
	for _, el := range strings.Split(p, "/") {
		if el == "" || el == "." || el == ".." {
			return "", source.ErrPrefixUnsupported
		}
	}
	for _, r := range p {
		if unicode.IsControl(r) || r == rcloneQuote || (r >= '␀' && r <= '␡') {
			return "", source.ErrPrefixUnsupported
		}
	}
	return p, nil
}
