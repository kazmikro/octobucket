package source

import "slices"

// Addressing is how the places of a connection are named: what a client
// lists for it and what the browser methods take.
type Addressing string

const (
	// AddressingBuckets: buckets, and keys in them.
	AddressingBuckets Addressing = "buckets"
	// AddressingPaths: paths from the root of the connection, no buckets
	// (the browser methods get no bucket).
	AddressingPaths Addressing = "paths"
	// AddressingNone: nothing to browse.
	AddressingNone Addressing = "none"
)

// AddressingOf decides it from a provider's matrix and the runtime of its
// kind (nil when none is attached): buckets need a BucketsRuntime, paths a
// FilesRuntime.
func AddressingOf(matrix []Feature, rt Runtime) Addressing {
	available := func(id FeatureID) bool {
		i := slices.IndexFunc(matrix, func(f Feature) bool { return f.ID == id })
		return i >= 0 && matrix[i].Status != StatusUnsupported
	}
	_, hasBuckets := rt.(BucketsRuntime)
	_, hasFiles := rt.(FilesRuntime)
	switch {
	case hasBuckets && available(FeatureBuckets):
		return AddressingBuckets
	case hasFiles && available(FeatureBrowse):
		return AddressingPaths
	}
	return AddressingNone
}
