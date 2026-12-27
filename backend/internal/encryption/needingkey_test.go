package encryption

import (
	"testing"

	"octobucket/backend/internal/source"
)

// A few remembered objects that need a key are asked again: one deleted
// since is forgotten, one rewritten plain is remembered as it is; more of
// them than may be asked are counted as remembered.
func TestNeedingKeyRechecksFewRememberedObjects(t *testing.T) {
	f := newFixture(t)
	for _, key := range []string{"p/doc-b", "p/gone", "p/rewritten"} {
		f.bucket.withKey[key] = f.bucket.withKey["doc-a"]
	}
	f.check(t, listed("p/doc-b"), listed("p/gone"), listed("p/rewritten"), listed("doc-a"))
	delete(f.bucket.withKey, "p/gone")
	delete(f.bucket.withKey, "p/rewritten")
	f.bucket.plain["p/rewritten"] = true

	got, err := f.checker.NeedingKey(t.Context(), "c", "b", "p/", 2, 5)
	if err != nil || got.Count != 3 || len(got.Examples) != 3 {
		t.Errorf("NeedingKey(recheck 2) = %+v, %v; want 3 remembered, not asked", got, err)
	}
	heads := f.bucket.heads
	got, err = f.checker.NeedingKey(t.Context(), "c", "b", "p/", 3, 5)
	if err != nil || got.Count != 1 || len(got.Examples) != 1 || got.Examples[0] != "p/doc-b" {
		t.Errorf("NeedingKey(recheck 3) = %+v, %v; want only p/doc-b", got, err)
	}
	if asked := f.bucket.heads - heads; asked != 3 {
		t.Errorf("NeedingKey(recheck 3) made %d requests, want 3", asked)
	}
	counts, err := f.checker.Summary(t.Context(), "c", "b", "p/")
	if err != nil || counts[source.EncryptionNotDetected] != 1 {
		t.Errorf("Summary() after the recheck = %v, %v; want p/rewritten as not detected", counts, err)
	}
	if got, err := f.checker.NeedingKey(t.Context(), "c", "b", "", 1, 5); err != nil || got.Count != 2 {
		t.Errorf("NeedingKey() of the bucket = %+v, %v; want doc-a and p/doc-b", got, err)
	}

	f.bucket.plain["p/doc-b"] = true
	delete(f.bucket.withKey, "p/doc-b")
	if got, err := f.checker.NeedingKey(t.Context(), "c", "b", "p/", 3, 5); err != nil || got.Count != 0 {
		t.Errorf("NeedingKey() once all are plain = %+v, %v; want none", got, err)
	}
}
