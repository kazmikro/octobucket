package storage

import (
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// DetailFeatureUnsupported marks the notImplemented error of a method of
// the core called on a connection that lacks the feature it needs; params
// name the feature (ParamFeature), which clients show by its name.
const DetailFeatureUnsupported = "featureUnsupported"

// ParamFeature is the param of DetailFeatureUnsupported: a source.FeatureID.
const ParamFeature = "feature"

// FeatureUnsupportedError is the error of a method that needs feature f,
// called on the connection named connName, which lacks it.
func FeatureUnsupportedError(connName string, f source.FeatureID) *rpc.Error {
	e := rpc.Errorf(rpc.KindNotImplemented, "connection %q does not support %s", connName, f)
	e.Data.Detail = DetailFeatureUnsupported
	return e.WithParams(map[string]any{ParamFeature: string(f)})
}
