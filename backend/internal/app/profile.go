package app

import (
	"context"
	"strings"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

// profile is what a client can do with a provider, a connection or a
// bucket. Clients decide nothing of their own (see docs/rpc.md, Profiles).
type profile struct {
	Kind       source.KindID     `json:"kind"`
	Provider   source.Descriptor `json:"provider"`
	Addressing source.Addressing `json:"addressing"`
	Features   []source.Feature  `json:"features"`
	// Warnings are those of the settings of the connection
	// (connection.profile only).
	Warnings []source.Warning `json:"warnings,omitempty"`
}

func (a *App) newProfile(p source.Provider, features []source.Feature) profile {
	d, _ := a.providers.Descriptor(p.ID())
	return profile{Kind: p.Kind(), Provider: d, Addressing: a.addressing(p), Features: features}
}

// addressing is how the connections of a provider name places; the browser
// methods (storage.Opener) follow the same answer.
func (a *App) addressing(p source.Provider) source.Addressing {
	matrix, _ := a.providers.Matrix(p.ID())
	rt, _ := a.providers.Runtime(p.Kind())
	return source.AddressingOf(matrix, rt)
}

// matrixProfile is a registered provider's matrix, with the params of its
// kind where the kind has any.
func (a *App) matrixProfile(id string) (profile, error) {
	p, ok := a.providers.Provider(id)
	if !ok {
		return profile{}, rpc.InvalidParamsf("unknown provider %q", id)
	}
	matrix, _ := a.providers.Matrix(id)
	if k, ok := a.providers.Kind(p.Kind()); ok {
		if pk, ok := k.(source.ParamsKind); ok {
			matrix = pk.WithParams(p, matrix)
		}
	}
	return a.newProfile(p, matrix), nil
}

func (a *App) providerProfile(_ context.Context, p providerParams) (profile, error) {
	return a.matrixProfile(p.Provider)
}

// connectionProfile is the provider's matrix without a bucket (no request
// is made), else the bucket's profile. A bucket of a kind whose runtime
// cannot probe one is refused as lacking buckets.
func (a *App) connectionProfile(ctx context.Context, p profileParams) (profile, error) {
	c, err := a.conns.Get(p.ConnID)
	if err != nil {
		return profile{}, err
	}
	var warnings []source.Warning
	if pr, ok := a.providers.Provider(c.Provider); ok {
		warnings = a.providers.Warnings(pr, c.Settings)
	}
	if p.Bucket == "" {
		out, err := a.matrixProfile(c.Provider)
		out.Warnings = warnings
		return out, err
	}
	pr, prober, ok := a.bucketProber(c.Provider)
	if !ok {
		return profile{}, storage.FeatureUnsupportedError(c.Name, source.FeatureBuckets)
	}
	matrix, _ := a.providers.Matrix(c.Provider)
	features, err := a.bucketFeatures(ctx, p, prober, matrix)
	if err != nil {
		return profile{}, err
	}
	out := a.newProfile(pr, features)
	out.Warnings = warnings
	return out, nil
}

func (a *App) bucketProber(providerID string) (source.Provider, source.BucketProber, bool) {
	p, ok := a.providers.Provider(providerID)
	if !ok {
		return nil, nil, false
	}
	rt, _ := a.providers.Runtime(p.Kind())
	prober, ok := rt.(source.BucketProber)
	return p, prober, ok
}

// bucketFeatures is the profile of a bucket as the runtime probes it,
// cached per connection and bucket.
func (a *App) bucketFeatures(
	ctx context.Context, p profileParams, prober source.BucketProber, matrix []source.Feature,
) ([]source.Feature, error) {
	key := p.ConnID + "/" + p.Bucket
	a.profilesMu.Lock()
	cached, ok := a.profiles[key]
	a.profilesMu.Unlock()
	if ok && !p.Fresh {
		return cached, nil
	}
	features, err := prober.ProbeBucket(ctx, p.ConnID, p.Bucket, matrix)
	if err != nil {
		return nil, err
	}
	a.profilesMu.Lock()
	a.profiles[key] = features
	a.profilesMu.Unlock()
	return features, nil
}

func (a *App) forgetBucketProfile(connID, bucket string) {
	a.profilesMu.Lock()
	defer a.profilesMu.Unlock()
	delete(a.profiles, connID+"/"+bucket)
}

func (a *App) forgetProfiles(connID string) {
	a.profilesMu.Lock()
	defer a.profilesMu.Unlock()
	for k := range a.profiles {
		if strings.HasPrefix(k, connID+"/") {
			delete(a.profiles, k)
		}
	}
}
