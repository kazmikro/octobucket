package jobs

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// KeyCheck is what reading a sample of one bucket side with the job's key
// for it has shown. rclone reads and writes a side with one key (or none),
// so objects that need another one fail one by one, or get overwritten
// with a different encryption.
type KeyCheck struct {
	Side Side `json:"side"`
	// KeyID is the job's key for the side ("" = none).
	KeyID   string `json:"keyId,omitempty"`
	Checked int    `json:"checked"`
	// NeedKey counts objects encrypted with a customer key while the side
	// has none.
	NeedKey int `json:"needKey"`
	// OtherKey counts objects the side's key does not open: encrypted with
	// another key, or not with a customer key at all.
	OtherKey int `json:"otherKey"`
	// Examples are up to maxKeyExamples keys of such objects.
	Examples []string `json:"examples"`
}

type Side string

const (
	SideSource Side = "source"
	SideDest   Side = "dest"
)

func (c KeyCheck) problems() int { return c.NeedKey + c.OtherKey }

// Verify is the read-back of what a run wrote under the destination key.
type Verify struct {
	KeyID string `json:"keyId"`
	// Written is how many files the run wrote; Checked of them were read
	// back (all, or a random sample of maxVerified).
	Written int `json:"written"`
	Checked int `json:"checked"`
	// Failed are up to maxKeyExamples files the key did not open.
	Failed []string `json:"failed"`
	// FailedCount counts all of them.
	FailedCount int `json:"failedCount"`
}

const (
	// keySample is how many objects of a side a key check reads.
	keySample = 20
	// maxVerified caps the read-back after a run.
	maxVerified    = 200
	maxKeyExamples = 5
)

// Store is what jobs read of the storages of their bucket sides; tests
// replace it.
type Store interface {
	// Sample returns up to n keys under prefix whose path below it passes
	// match (nil = every key).
	Sample(
		ctx context.Context, connID, bucket, prefix string, n int, match rclone.MatchFunc,
	) ([]string, error)
	// Read checks that the customer key (nil = none) opens the object
	// without reading its data.
	Read(ctx context.Context, connID, bucket, key string, ck *source.CustomerKey) error
	// DeletesRecoverable tells whether objects deleted from the bucket can
	// still be restored.
	DeletesRecoverable(ctx context.Context, connID, bucket string) (bool, error)
	// KnownCustomerKey counts the current objects under prefix that the
	// catalog remembers as encrypted with a customer key, with up to
	// examples of their keys. When there are at most recheck of them, each
	// is asked again first, and what is gone or now plain is forgotten.
	KnownCustomerKey(
		ctx context.Context, connID, bucket, prefix string, recheck, examples int,
	) (Remembered, error)
	// CheckWrites asks the bucket whether it takes writes now, as
	// source.CheckWrites does.
	CheckWrites(ctx context.Context, connID, bucket string) error
}

// validateKey checks the key of a bucket side. A destination whose bucket
// has a key must name a key: a job never writes plain
// objects there by omission.
func (m *Manager) validateKey(ctx context.Context, field string, e *Endpoint) error {
	if e.KeyID == "" {
		if field == "dest" && m.keys.DefaultFor(e.ConnID, e.Bucket).KeyID != "" {
			// Where a job cannot write with a key at all, that is why.
			if err := m.checkRemoteKey(field, e.ConnID); err != nil {
				return err
			}
			return destinationKeyRequired()
		}
		return m.checkRemembered(ctx, field, *e)
	}
	if !m.keys.Has(e.KeyID) {
		return rpc.Problemf(field, ProblemKeyNotFound, "%s key not found", field)
	}
	ok, err := m.conns.Available(e.ConnID, source.FeatureSSEC)
	if err != nil {
		return err
	}
	if !ok {
		return rpc.Problemf(field, ProblemKeyUnsupported,
			"the provider of the %s connection has no customer keys", field)
	}
	return m.checkRemoteKey(field, e.ConnID)
}

// Remembered is what the catalog knows of objects under a customer key.
type Remembered struct {
	Count    int
	Examples []string
}

func (m *Manager) checkRemoteKey(field, connID string) error {
	c, err := m.conns.Get(connID)
	if err != nil {
		return err
	}
	rt, _ := m.providers.Runtime(c.Kind)
	if check, ok := rt.(source.RemoteKeyChecker); ok {
		return check.CheckRemoteKey(field)
	}
	return nil
}

// jobKeys reports whether jobs can read or write the side field of the
// connection with a customer key.
func (m *Manager) jobKeys(field, connID string) (bool, error) {
	c, err := m.conns.Get(connID)
	if err != nil {
		return false, err
	}
	rt, _ := m.providers.Runtime(c.Kind)
	check, ok := rt.(source.RemoteKeyChecker)
	return !ok || check.CheckRemoteKey(field) == nil, nil
}

// keyObjects is the refusal of a side without a key where jobs cannot use
// customer keys at all, and objects under the side need one: naming a key
// would not help, so the user is told what does.
func keyObjects(field string, count int, examples []string) *rpc.Error {
	e := rpc.Problemf(field, ProblemKeyObjects,
		"%d %s objects are known to be encrypted with a customer key, "+
			"and jobs cannot use customer keys on this storage", count, field)
	return e.WithParams(keyObjectsParams(count, examples))
}

func keyObjectsParams(count int, examples []string) map[string]any {
	p := map[string]any{"count": count}
	if len(examples) > 0 {
		p["example"] = examples[0]
	}
	return p
}

func destinationKeyRequired() error {
	return rpc.Problemf("dest", ProblemDestKeyRequired,
		"the destination bucket encrypts with a key; choose the key to write with")
}

func (m *Manager) access(ctx context.Context, keyID string) (*source.CustomerKey, error) {
	if keyID == "" {
		return nil, nil
	}
	k, err := m.keys.Material(ctx, keyID)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// customerKeys reports whether objects of a side can be under a customer
// key: it is a bucket, and it has a key or its provider offers them. A
// bucket whose default key was cleared still holds what was written with it.
func (m *Manager) customerKeys(e Endpoint) (bool, error) {
	switch {
	case !e.inBucket():
		return false, nil
	case e.KeyID != "" || m.keys.DefaultFor(e.ConnID, e.Bucket).KeyID != "":
		return true, nil
	}
	return m.conns.Available(e.ConnID, source.FeatureSSEC)
}

// checkRemembered refuses a side without a key under whose path the catalog
// remembers objects encrypted with a customer key: the job could not read
// them, or would replace them with plain ones. A few such entries are asked
// again first; more of them, or ones that cannot be asked, refuse rather
// than allow.
func (m *Manager) checkRemembered(ctx context.Context, field string, e Endpoint) error {
	if ok, err := m.customerKeys(e); err != nil || !ok {
		return err
	}
	r, err := m.store.KnownCustomerKey(
		ctx, e.ConnID, e.Bucket, e.Prefix, keySample, maxKeyExamples)
	switch {
	case err != nil:
		return fmt.Errorf("read the catalog: %w", err)
	case r.Count == 0:
		return nil
	}
	usable, err := m.jobKeys(field, e.ConnID)
	if err != nil {
		return err
	}
	if !usable {
		return keyObjects(field, r.Count, r.Examples)
	}
	params := keyObjectsParams(r.Count, r.Examples)
	if field == "source" {
		return rpc.Problemf(field, DetailSourceKeys,
			"%d source objects are known to be encrypted with a key, "+
				"and the job reads without one", r.Count).WithParams(params)
	}
	return rpc.Problemf(field, DetailDestEncrypted,
		"%d destination objects are known to be encrypted with a key, "+
			"and the job writes without one", r.Count).WithParams(params)
}

// checkKeys reads a sample of each side that can hold objects under a
// customer key with the job's key for it, also when the job names none.
func (m *Manager) checkKeys(ctx context.Context, j Job) ([]KeyCheck, error) {
	var checks []KeyCheck
	for _, side := range []struct {
		name Side
		e    Endpoint
	}{{name: SideSource, e: j.Source}, {name: SideDest, e: j.Dest}} {
		ok, err := m.customerKeys(side.e)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		// The destination is checked whole: objects the filters leave
		// alone stay in the same bucket and must not be under another key.
		var match rclone.MatchFunc
		if side.name == SideSource && !j.Filters.IsZero() {
			var err error
			if match, err = j.Filters.Matcher(time.Now()); err != nil {
				return nil, err
			}
		}
		c, err := m.checkSide(ctx, side.name, side.e, match)
		if err != nil {
			return nil, err
		}
		checks = append(checks, c)
	}
	return checks, nil
}

func (m *Manager) checkSide(
	ctx context.Context, side Side, e Endpoint, match rclone.MatchFunc,
) (KeyCheck, error) {
	c := KeyCheck{Side: side, KeyID: e.KeyID, Examples: []string{}}
	acc, err := m.access(ctx, e.KeyID)
	if err != nil {
		return KeyCheck{}, err
	}
	keys, err := m.store.Sample(ctx, e.ConnID, e.Bucket, e.Prefix, keySample, match)
	if err != nil {
		return KeyCheck{}, err
	}
	for _, key := range keys {
		err := m.store.Read(ctx, e.ConnID, e.Bucket, key, acc)
		switch kindOf(err) {
		case "":
		case rpc.KindKeyRequired:
			c.NeedKey++
		case rpc.KindKeyMismatch:
			c.OtherKey++
		case rpc.KindNotFound:
			continue // deleted since the listing
		default:
			return KeyCheck{}, err
		}
		c.Checked++
		if err != nil && len(c.Examples) < maxKeyExamples {
			c.Examples = append(c.Examples, key)
		}
	}
	return c, nil
}

// keyConflict refuses a run of j that the key checks show would fail or
// leave the destination with objects under different keys.
func (m *Manager) keyConflict(j Job, checks []KeyCheck) error {
	for _, c := range checks {
		if c.problems() == 0 {
			continue
		}
		e := j.Source
		if c.Side == SideDest {
			e = j.Dest
		}
		usable, err := m.jobKeys(string(c.Side), e.ConnID)
		if err != nil {
			return err
		}
		if c.KeyID == "" && !usable {
			e := rpc.Errorf(rpc.KindConflict,
				"%d of %d checked %s objects are encrypted with a customer key, "+
					"and jobs cannot use customer keys on this storage",
				c.problems(), c.Checked, c.Side)
			e.Data.Detail = ProblemKeyObjects
			return e.WithParams(keyObjectsParams(c.problems(), c.Examples))
		}
		switch {
		case c.Side == SideSource:
			return conflict(DetailSourceKeys,
				"%d of %d checked source objects cannot be read with the job's key",
				c.problems(), c.Checked)
		case c.NeedKey > 0:
			return conflict(DetailDestEncrypted,
				"%d of %d checked destination objects are encrypted with a key, "+
					"and the job writes without one", c.NeedKey, c.Checked)
		default:
			return conflict(DetailDestKeys,
				"%d of %d checked destination objects are encrypted with another key",
				c.OtherKey, c.Checked)
		}
	}
	return nil
}

// written collects what a run wrote: every file goes to the Written hook,
// a random sample of them is read back afterwards.
type written struct {
	count  int
	sample []string
}

// add keeps a uniform random sample of maxVerified files (reservoir
// sampling): the read-back must not grow with the run.
func (w *written) add(path string) {
	w.count++
	if len(w.sample) < maxVerified {
		w.sample = append(w.sample, path)
		return
	}
	if i := rand.IntN(w.count); i < maxVerified {
		w.sample[i] = path
	}
}

func kindOf(err error) string {
	if err == nil {
		return ""
	}
	return rpc.AsError(err).Kind()
}

// verify reads back the sampled files of a run with the destination key.
func (m *Manager) verify(ctx context.Context, e Endpoint, w *written) (*Verify, error) {
	acc, err := m.access(ctx, e.KeyID)
	if err != nil {
		return nil, err
	}
	v := &Verify{KeyID: e.KeyID, Written: w.count, Failed: []string{}}
	for _, path := range w.sample {
		err := m.store.Read(ctx, e.ConnID, e.Bucket, e.Prefix+path, acc)
		switch kindOf(err) {
		case "":
		case rpc.KindKeyRequired, rpc.KindKeyMismatch:
			v.FailedCount++
			if len(v.Failed) < maxKeyExamples {
				v.Failed = append(v.Failed, path)
			}
		case rpc.KindNotFound:
			continue // replaced or deleted since
		default:
			return nil, err
		}
		v.Checked++
	}
	return v, nil
}

// CheckKeyUnused refuses to let a key go while a job reads or writes with
// it: the job could not run, and nothing else would show why.
func (m *Manager) CheckKeyUnused(keyID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.Source.KeyID == keyID || j.Dest.KeyID == keyID {
			return conflict(DetailKeyInUse,
				"the job %q uses the key; change the job first", j.Name)
		}
	}
	return nil
}
