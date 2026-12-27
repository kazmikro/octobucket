package s3kind

import (
	"net"
	"regexp"
	"strings"
)

// Problems of a bucket name (Quirks.ValidateBucketName). They reach clients
// as error details and the result of bucket.checkName.
const (
	BucketNameLength   = "bucketNameLength"
	BucketNameChars    = "bucketNameChars"
	BucketNameAdjacent = "bucketNameAdjacent"
	BucketNameIP       = "bucketNameIp"
	BucketNameReserved = "bucketNameReserved"
)

var bucketNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*[a-z0-9]$`)

// The length of a general purpose S3 bucket name.
const (
	MinBucketName = 3
	MaxBucketName = 63
)

// BucketNameProblem is what is wrong with a bucket name: a code of
// BucketNameProblems ("" for a name the provider takes) and the values its
// text shows (the bounds of the length).
type BucketNameProblem struct {
	Code   string
	Params map[string]any
}

// BucketNameProblems lists every problem code a provider may report.
func BucketNameProblems() []string {
	return []string{
		BucketNameLength, BucketNameChars, BucketNameAdjacent, BucketNameIP, BucketNameReserved,
	}
}

// ValidateBucketName applies the naming rules of general purpose S3 buckets
// that S3-compatible services share.
func (Default) ValidateBucketName(name string) BucketNameProblem {
	switch {
	case len(name) < MinBucketName || len(name) > MaxBucketName:
		return BucketNameProblem{
			Code:   BucketNameLength,
			Params: map[string]any{"min": MinBucketName, "max": MaxBucketName},
		}
	case !bucketNameRe.MatchString(name):
		return BucketNameProblem{Code: BucketNameChars}
	case strings.Contains(name, ".."), strings.Contains(name, ".-"), strings.Contains(name, "-."):
		return BucketNameProblem{Code: BucketNameAdjacent}
	case net.ParseIP(name) != nil:
		return BucketNameProblem{Code: BucketNameIP}
	}
	return BucketNameProblem{}
}
