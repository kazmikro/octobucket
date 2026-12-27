package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

// savedConns is what the methods of the kinds read of the saved connections.
type savedConns interface {
	Get(connID string) (conn.Connection, error)
}

// kindHooks is what the core does around the methods of the kinds: tell
// what the application is writing into a bucket now, forget the cached
// profile of a bucket, and count a deletion in flight.
type kindHooks interface {
	writingInto(connID, bucket string) bucketWrites
	forgetBucketProfile(connID, bucket string)
	deleting() (end func())
}

// registerKindMethods registers the methods the runtimes of the kinds bring
// (source.MethodsRuntime), after every method of the core: a name that is
// taken already is an error.
func registerKindMethods(
	srv *rpc.Server, reg *source.Registry, conns savedConns, w kindHooks,
) error {
	taken := make(map[string]source.KindID)
	for _, m := range srv.Methods() {
		taken[m] = ""
	}
	for _, kr := range reg.Runtimes() {
		mr, ok := kr.Runtime.(source.MethodsRuntime)
		if !ok {
			continue
		}
		for _, m := range mr.Methods() {
			if owner, dup := taken[m.Name]; dup {
				if owner == "" {
					return fmt.Errorf("kind %s: method %s is a method of the core", kr.Kind, m.Name)
				}
				return fmt.Errorf("kind %s: method %s is a method of kind %s", kr.Kind, m.Name, owner)
			}
			taken[m.Name] = kr.Kind
			srv.Handle(m.Name, kindMethod(kr.Kind, mr, m, reg, conns, w))
		}
	}
	return nil
}

// kindMethod calls the handler of a method of the kind owner for the
// connections of that kind only: after the params are checked, a connection
// of another kind (or of a provider no longer registered) gets the owner's
// refusal, and one whose provider lacks the feature of the method gets
// featureUnsupported. Params that name no connection go to the handler, which answers
// them. A method that blocks writes is refused while w writes into its
// bucket (source.DetailWritesActive); one that changes the profile of its
// bucket has it forgotten after it succeeded; one that deletes counts as a
// deletion in app.activity while it runs.
func kindMethod(
	owner source.KindID, rt source.MethodsRuntime, m source.Method, reg *source.Registry,
	conns savedConns, w kindHooks,
) rpc.Handler {
	return func(ctx context.Context, params json.RawMessage) (any, error) {
		if m.Validate != nil {
			if err := m.Validate(params); err != nil {
				return nil, err
			}
		}
		var named struct {
			ConnID string `json:"connectionId"`
			Bucket string `json:"bucket"`
		}
		if err := json.Unmarshal(params, &named); err != nil || named.ConnID == "" {
			return m.Handler(ctx, params)
		}
		c, err := conns.Get(named.ConnID)
		if err != nil {
			return nil, err
		}
		if p, ok := reg.Provider(c.Provider); !ok || p.Kind() != owner {
			return nil, rt.Refuse(c.Name)
		}
		if lacksFeature(reg, c.Provider, m.Feature) {
			return nil, storage.FeatureUnsupportedError(c.Name, m.Feature)
		}
		if m.BlocksWrites && w != nil {
			if err := w.writingInto(named.ConnID, named.Bucket).refusal(); err != nil {
				return nil, err
			}
		}
		if m.Deletes && w != nil {
			defer w.deleting()()
		}
		out, err := m.Handler(ctx, params)
		if err == nil && m.ChangesProfile && w != nil {
			w.forgetBucketProfile(named.ConnID, named.Bucket)
		}
		return out, err
	}
}

// lacksFeature is whether the matrix of the provider lists feature as
// unsupported; a method that needs no feature (feature "") never lacks one.
func lacksFeature(reg *source.Registry, providerID string, feature source.FeatureID) bool {
	if feature == "" {
		return false
	}
	matrix, _ := reg.Matrix(providerID)
	return slices.ContainsFunc(matrix, func(f source.Feature) bool {
		return f.ID == feature && f.Status == source.StatusUnsupported
	})
}
