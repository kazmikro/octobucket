package s3kind

import "octobucket/backend/internal/rpc"

// ServerErrorKind classifies the error codes of particular S3 server
// software rather than of a provider: any connection may lead to a MinIO
// server.
func ServerErrorKind(code string) (kind string, ok bool) {
	switch code {
	case "XMinioInvalidObjectName":
		return rpc.KindValidation, true
	}
	return "", false
}
