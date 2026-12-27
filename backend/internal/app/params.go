package app

import (
	"errors"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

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

// bucketScoped is implemented by the params of methods that work on one bucket.
type bucketScoped interface {
	ref() bucketRef
}

type items[T any] struct {
	Items []T `json:"items"`
}

type opProgress struct {
	OpID  string `json:"opId"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

// rpc.Typed calls Validate only when the params type has it; a misspelled
// method would silently skip validation.
var (
	_ rpc.Validator = (*bucketRef)(nil)
	_ rpc.Validator = (*objectRef)(nil)
)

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

// check answers the check methods: a problem code the client translates and
// the input field it is about; both empty when there is no problem.
type check struct {
	Field  string `json:"field,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Params are the values the text of the reason shows.
	Params map[string]any `json:"params,omitempty"`
}

// refusalCheck turns a refusal of writes (source.WritesRefusedError) into
// a check of field; other errors stay errors.
func refusalCheck(field string, err error) (check, error) {
	var r *source.WritesRefusedError
	if !errors.As(err, &r) {
		return check{}, err
	}
	return check{Field: field, Reason: r.Err.Data.Detail, Params: r.Err.Data.Params}, nil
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
