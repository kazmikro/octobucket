package s3x

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

var _ source.MethodsRuntime = Runtime{}

// Methods are the RPC methods of the S3 kind: the administration of a
// bucket that only S3 has (docs/rpc.md).
func (r Runtime) Methods() []source.Method {
	var ms []source.Method
	for _, group := range [][]source.Method{
		r.bucketMethods(), r.lifecycleMethods(), r.lockMethods(), r.policyMethods(),
		r.keyGrantMethods(), r.uploadMethods(),
	} {
		ms = append(ms, group...)
	}
	return ms
}

// Refuse is kindNotS3.
func (Runtime) Refuse(connName string) error { return KindNotS3Error(connName) }

// method makes fn the method name; its params are checked before the core
// looks at the connection.
func method[P any, R any](name string, fn func(context.Context, P) (R, error)) source.Method {
	return source.Method{
		Name: name,
		Validate: func(raw json.RawMessage) error {
			_, err := rpc.Decode[P](raw)
			return err
		},
		Handler: rpc.Typed(fn),
	}
}

// needs makes the method need the feature of the profile (source.Method.Feature).
func needs(f source.FeatureID, m source.Method) source.Method {
	m.Feature = f
	return m
}

func blocksWrites(m source.Method) source.Method {
	m.BlocksWrites = true
	return m
}

func deletes(m source.Method) source.Method {
	m.Deletes = true
	return m
}

func changesProfile(m source.Method) source.Method {
	m.ChangesProfile = true
	return m
}

// inBucket gives fn the client for the region of the bucket of its params.
func inBucket[P bucketScoped, R any](
	r Runtime, fn func(ctx context.Context, c *s3.Client, p P) (R, error),
) func(context.Context, P) (R, error) {
	return func(ctx context.Context, p P) (R, error) {
		ref := p.ref()
		c, err := r.clients.ForBucket(ctx, ref.ConnID, ref.Bucket)
		if err != nil {
			var zero R
			return zero, err
		}
		return fn(ctx, c, p)
	}
}

// bucketRef addresses a bucket through a saved connection.
type bucketRef struct {
	ConnID string `json:"connectionId"`
	Bucket string `json:"bucket"`
}

func (r bucketRef) Validate() error {
	return firstErr(required("connectionId", r.ConnID), required("bucket", r.Bucket))
}

func (r bucketRef) ref() bucketRef { return r }

// objectRef addresses an object, or one version of it.
type objectRef struct {
	bucketRef

	Key       string `json:"key"`
	VersionID string `json:"versionId,omitempty"`
}

func (r objectRef) Validate() error {
	return firstErr(r.bucketRef.Validate(), required("key", r.Key))
}

// versionParams addresses one version: unlike objectRef, versionId is required.
type versionParams struct {
	objectRef
}

func (p versionParams) Validate() error {
	return firstErr(p.objectRef.Validate(), required("versionId", p.VersionID))
}

type bucketScoped interface {
	ref() bucketRef
}

// rpc.Decode calls Validate only when the params type has it; a misspelled
// method would silently skip validation.
var (
	_ rpc.Validator = (*bucketRef)(nil)
	_ rpc.Validator = (*objectRef)(nil)
	_ rpc.Validator = (*versionParams)(nil)
)

type items[T any] struct {
	Items []T `json:"items"`
}

// newItems wraps a list result; nil becomes [] (the UI expects an array).
func newItems[T any](list []T) items[T] {
	if list == nil {
		list = []T{}
	}
	return items[T]{Items: list}
}

// check answers the check methods as the core's checks do: a problem code
// the client translates and the input field it is about; both empty when
// there is no problem.
type check struct {
	Field  string         `json:"field,omitempty"`
	Reason string         `json:"reason,omitempty"`
	Params map[string]any `json:"params,omitempty"`
}

// checkOf turns a coded validation error (rpc.Problemf) into a check; other
// errors stay errors.
func checkOf(err error) (check, error) {
	var e *rpc.Error
	switch {
	case err == nil:
		return check{}, nil
	case errors.As(err, &e) && e.Kind() == rpc.KindValidation && e.Data.Detail != "":
		return check{Field: e.Data.Field, Reason: e.Data.Detail, Params: e.Data.Params}, nil
	}
	return check{}, err
}

// checkOfLocked is checkOf that also takes the coded refusals of a lock
// (kind locked) as the answer of a check.
func checkOfLocked(err error) (check, error) {
	var e *rpc.Error
	if errors.As(err, &e) && e.Kind() == rpc.KindLocked && e.Data.Detail != "" && e.Data.Field != "" {
		return check{Field: e.Data.Field, Reason: e.Data.Detail, Params: e.Data.Params}, nil
	}
	return checkOf(err)
}

func required(field, v string) error {
	if v == "" {
		return rpc.InvalidParamsf("%s is required", field)
	}
	return nil
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
