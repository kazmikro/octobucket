package source

import (
	"context"
	"encoding/json"
)

// Method is an RPC method a kind adds for the connections of its own;
// Handler has the shape of rpc.Handler.
type Method struct {
	Name string
	// Validate, when set, checks the params before the core looks at the
	// connection, so that a mistake in them is answered before a connection
	// of another kind is refused.
	Validate func(params json.RawMessage) error
	Handler  func(ctx context.Context, params json.RawMessage) (any, error)
	// Feature, when set, is the feature of the profile the method needs: the
	// core refuses it on a connection whose provider lists the feature as
	// unsupported, as the profile tells clients.
	Feature FeatureID
	// BlocksWrites marks a method after which the bucket of its params
	// ("connectionId", "bucket") refuses writes (its WriteGuard): the core
	// refuses it while the application itself is writing into that bucket
	// (uploads, copies, jobs that are queued or running), whose writes the
	// guard asked only before they started.
	BlocksWrites bool
	// ChangesProfile marks a method after which the profile of the bucket
	// of its params may differ (S3: versioning decides about moves): the
	// core forgets the bucket's cached profile once it succeeded.
	ChangesProfile bool
	// Deletes marks a method that deletes data for as long as its call
	// lasts: the core reports a call in flight among the operations
	// quitting would cancel.
	Deletes bool
}

// DetailWritesActive refuses a method that blocks writes (BlocksWrites)
// while the application is writing into its bucket. Params: uploads, copies
// (counts) and jobs (names).
const DetailWritesActive = "bucketWritesActive"

// MethodsRuntime is a runtime that adds RPC methods of its own. The core
// calls a Handler only for a connection of the runtime's kind, or with
// params that name no connection ("connectionId").
type MethodsRuntime interface {
	Methods() []Method
	// Refuse is the error of one of these methods called on the connection
	// named connName, of another kind.
	Refuse(connName string) error
}
