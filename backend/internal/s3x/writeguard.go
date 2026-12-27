package s3x

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// DetailBucketEmptying refuses a write into a bucket that the emptying rules
// (ScheduleEmpty) are emptying: the provider would delete what is written.
// Params: since and, when known, expected (YYYY-MM-DD).
const DetailBucketEmptying = "bucketEmptying"

// DetailEmptyingUnchecked refuses a write into a bucket whose lifecycle
// rules could not be read for a reason that may pass (network, a server
// error, throttling): whether the provider is emptying the bucket is
// unknown, and trying again may tell. Params: reason (the error's message).
const DetailEmptyingUnchecked = "bucketEmptyingUnchecked"

// emptyingTTL is how long the emptying state of a bucket as last read
// decides about writes. Whatever changes the rules through this application
// (bucket.scheduleEmpty, cancelEmpty, putLifecycle, deleteLifecycle,
// bucket.delete, an edited or removed connection) drops it at once, so only
// a change made by another client is seen up to this late: little against
// the day the rules wait before they delete anything.
const emptyingTTL = time.Minute

var _ source.WriteGuard = (*objects)(nil)

// CheckWrites refuses writes while the emptying rules are in the bucket.
// A provider that cannot empty a bucket by rules is not asked: this
// application could not have scheduled the emptying there. What a failed
// read of the rules means is lifecycleReadFailure's to say.
func (o *objects) CheckWrites(ctx context.Context) error {
	if o.noEmptying {
		return nil
	}
	st, err := o.emptyingState(ctx)
	if err != nil || st.since == "" {
		return err
	}
	return emptyingRefusal(st)
}

func (o *objects) emptyingState(ctx context.Context) (emptying, error) {
	k := bucketKey{connID: o.connID, bucket: o.bucket}
	st, gen, ok := o.emptying.lookup(k)
	if ok {
		return st, nil
	}
	since, _, err := readEmptySince(ctx, o.c, o.bucket)
	if err != nil {
		return emptying{}, err
	}
	st = emptying{since: since, expected: EmptyExpectedFor(ctx, o.c, o.bucket, since)}
	o.emptying.store(k, gen, st)
	return st, nil
}

func emptyingRefusal(st emptying) error {
	params := map[string]any{"since": st.since}
	if st.expected != "" {
		params["expected"] = st.expected
	}
	e := rpc.Errorf(rpc.KindConflict,
		"the bucket is being emptied by lifecycle rules since %s and the provider deletes "+
			"everything written into it; stop the emptying first", st.since).
		WithDetail(DetailBucketEmptying).WithParams(params)
	return &source.WritesRefusedError{Err: e}
}

func refusalOf(err error) *Refusal {
	var r *source.WritesRefusedError
	if !errors.As(err, &r) {
		return nil
	}
	return &Refusal{Reason: r.Err.Data.Detail, Params: r.Err.Data.Params}
}

// readEmptySince reads the start day of the emptying of a bucket ("" when
// none). known is false when the credentials may not read the rules.
func readEmptySince(ctx context.Context, c *s3.Client, bucket string) (string, bool, error) {
	out, err := c.GetBucketLifecycleConfiguration(ctx, &s3.GetBucketLifecycleConfigurationInput{
		Bucket: aws.String(bucket),
	})
	if err == nil {
		return emptySince(viewsOf(out.Rules)), true, nil
	}
	known, failure := lifecycleReadFailure(err)
	return "", known, failure
}

// lifecycleReadFailure says what a failed read of a bucket's lifecycle rules
// means for writes into it: nil allows them (known tells whether the rules
// were seen to be absent), an error refuses them.
//
//   - No configuration, or a server that does not implement lifecycle
//     (NotImplemented and the like, or a 400/404/405 answer about the
//     request rather than the bucket: S3-compatible servers without the
//     API reject the unknown ?lifecycle subresource so) allow: there are no
//     rules, and none can have been added through this API.
//   - Access denied allows, unknown: such credentials could not have added
//     the rules here, and refusing would make write-only credentials useless.
//   - Bad credentials, a missing bucket, a region or TLS problem refuse with
//     that error: the write would fail the same way.
//   - Anything else (network, timeouts, 5xx, throttling, a conflicting
//     operation) may pass: refused with DetailEmptyingUnchecked, so that the
//     user retries rather than writes into a bucket that may be emptied.
func lifecycleReadFailure(err error) (known bool, failure error) {
	if errors.Is(err, context.Canceled) {
		return false, err
	}
	if isCode(err, "NoSuchLifecycleConfiguration") || notImplemented(err) {
		return true, nil
	}
	mapped := MapError(err)
	switch {
	case isKind(mapped, rpc.KindNotImplemented):
		return true, nil
	case isKind(mapped, rpc.KindAccessDenied):
		return false, nil
	case isKind(mapped, rpc.KindAuth, rpc.KindTLS),
		isCode(err, "NoSuchBucket", "AuthorizationHeaderMalformed", "PermanentRedirect",
			"IllegalLocationConstraintException"):
		return false, mapped
	}
	var hre *awshttp.ResponseError
	if errors.As(err, &hre) {
		switch hre.HTTPStatusCode() {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed:
			return true, nil
		}
	}
	e := rpc.AsError(mapped)
	refusal := rpc.Errorf(e.Kind(),
		"could not check whether the bucket is being emptied: %s", e.Message).
		WithDetail(DetailEmptyingUnchecked).WithParams(map[string]any{"reason": e.Message})
	return false, refusal
}

type bucketKey struct {
	connID string
	bucket string
}

type emptying struct {
	since    string
	expected string
}

type emptyingEntry struct {
	state emptying
	read  time.Time
}

// emptyingCache keeps the emptying state of buckets for emptyingTTL. A nil
// cache keeps nothing.
type emptyingCache struct {
	now func() time.Time

	mu sync.Mutex
	// gen counts forgets: a state read before one must not be stored after
	// it.
	gen     uint64
	entries map[bucketKey]emptyingEntry
}

func newEmptyingCache(now func() time.Time) *emptyingCache {
	return &emptyingCache{now: now, entries: make(map[bucketKey]emptyingEntry)}
}

// lookup returns the state of a bucket while it is fresh, and the
// generation to store a newly read one with.
func (c *emptyingCache) lookup(k bucketKey) (emptying, uint64, bool) {
	if c == nil {
		return emptying{}, 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[k]
	if !ok || c.now().Sub(e.read) >= emptyingTTL {
		return emptying{}, c.gen, false
	}
	return e.state, c.gen, true
}

// store keeps what was read in generation gen, unless something was
// forgotten since.
func (c *emptyingCache) store(k bucketKey, gen uint64, st emptying) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return
	}
	c.entries[k] = emptyingEntry{state: st, read: c.now()}
}

// forget drops the state of a bucket, or of every bucket of the connection
// for bucket "".
func (c *emptyingCache) forget(connID, bucket string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	for k := range c.entries {
		if k.connID == connID && (bucket == "" || k.bucket == bucket) {
			delete(c.entries, k)
		}
	}
}
