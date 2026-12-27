package s3x

import (
	"context"
	"crypto/md5" //nolint:gosec // the SSE-C protocol identifies keys by MD5
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/source"
)

type featureProbe struct {
	id     source.FeatureID
	call   func() error
	absent []string
}

// Probe asks the server about the features of one bucket, without side
// effects, for source.Merge. Only conclusive answers are returned: access
// denied, for one, says nothing about the feature.
func Probe(ctx context.Context, c *s3.Client, bucket string) []source.Feature {
	probes := bucketProbes(ctx, c, bucket)

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		res = make([]source.Feature, 0, len(probes)+1)
	)
	add := func(f source.Feature) {
		mu.Lock()
		defer mu.Unlock()
		f.Source = source.OriginProbe
		res = append(res, f)
	}
	wg.Go(func() {
		if f, ok := probeCustomerKeys(ctx, c, bucket); ok {
			add(f)
		}
	})
	for _, p := range probes {
		wg.Go(func() {
			if st, ok := probeResult(p.call(), p.absent...); ok {
				f := source.Feature{ID: p.id, Status: st}
				if st == source.StatusUnsupported {
					f.Reason = source.ReasonProbeNotImplemented
				}
				add(f)
			}
		})
	}
	wg.Wait()
	order := source.Features()
	slices.SortFunc(res, func(a, b source.Feature) int {
		return slices.Index(order, a.ID) - slices.Index(order, b.ID)
	})
	return res
}

func bucketProbes(ctx context.Context, c *s3.Client, bucket string) []featureProbe {
	b := aws.String(bucket)
	return []featureProbe{
		{
			id: source.FeatureVersioning,
			call: func() error {
				_, err := c.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: b})
				return err
			},
		},
		{
			id: source.FeatureObjectLock,
			call: func() error {
				_, err := c.GetObjectLockConfiguration(ctx,
					&s3.GetObjectLockConfigurationInput{Bucket: b})
				return err
			},
			absent: []string{
				"ObjectLockConfigurationNotFoundError",
				"ObjectLockConfigurationNotFound",
				"NoSuchObjectLockConfiguration",
			},
		},
		{
			id: source.FeatureLifecycle,
			call: func() error {
				_, err := c.GetBucketLifecycleConfiguration(ctx,
					&s3.GetBucketLifecycleConfigurationInput{Bucket: b})
				return err
			},
			absent: []string{"NoSuchLifecycleConfiguration"},
		},
		{
			id: source.FeaturePolicies,
			call: func() error {
				_, err := c.GetBucketPolicy(ctx, &s3.GetBucketPolicyInput{Bucket: b})
				return err
			},
			absent: []string{"NoSuchBucketPolicy"},
		},
		{
			id: source.FeatureMultipartUploads,
			call: func() error {
				_, err := c.ListMultipartUploads(ctx,
					&s3.ListMultipartUploadsInput{Bucket: b, MaxUploads: aws.Int32(1)})
				return err
			},
		},
	}
}

// probeCustomerKeys looks for a refusal of SSE-C without writing anything:
// the bucket's own setting (Amazon S3 can block SSE-C per bucket), then a
// HEAD with a customer key for an object that does not exist. Only a
// refusal is conclusive: a server that ignores the key answers "not found"
// just like one that supports it.
func probeCustomerKeys(ctx context.Context, c *s3.Client, bucket string) (source.Feature, bool) {
	if !customerKeysOverTLS(aws.ToString(c.Options().BaseEndpoint)) {
		return customerKeysNeedTLS(), true
	}
	enc, err := c.GetBucketEncryption(ctx, &s3.GetBucketEncryptionInput{Bucket: aws.String(bucket)})
	if err == nil && enc.ServerSideEncryptionConfiguration != nil {
		for _, rule := range enc.ServerSideEncryptionConfiguration.Rules {
			if rule.BlockedEncryptionTypes == nil {
				continue
			}
			if slices.Contains(rule.BlockedEncryptionTypes.EncryptionType, types.EncryptionTypeSseC) {
				return source.Feature{
					ID:     source.FeatureSSEC,
					Status: source.StatusDisabled,
					Reason: source.ReasonSSECBlockedByBucket,
				}, true
			}
		}
	}
	var key [32]byte
	_, _ = rand.Read(key[:])
	sum := md5.Sum(key[:]) //nolint:gosec // the SSE-C protocol identifies keys by MD5
	_, err = c.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket:               aws.String(bucket),
		Key:                  aws.String(".octobucket-sse-c-probe-" + hex.EncodeToString(key[:4])),
		SSECustomerAlgorithm: aws.String("AES256"),
		SSECustomerKey:       aws.String(base64.StdEncoding.EncodeToString(key[:])),
		SSECustomerKeyMD5:    aws.String(base64.StdEncoding.EncodeToString(sum[:])),
	})
	var re *awshttp.ResponseError
	if notImplemented(err) || (errors.As(err, &re) && re.HTTPStatusCode() == http.StatusBadRequest) {
		return source.Feature{
			ID:     source.FeatureSSEC,
			Status: source.StatusUnsupported,
			Reason: source.ReasonSSECRefusedByServer,
		}, true
	}
	return source.Feature{}, false
}

func customerKeysNeedTLS() source.Feature {
	return source.Feature{ID: source.FeatureSSEC, Status: source.StatusUnsupported, Reason: source.ReasonSSECHTTPSOnly}
}

func notImplemented(err error) bool {
	return isCode(err, "NotImplemented", "XNotImplemented", "NotSupported", "UnsupportedOperation")
}

// probeResult is supported or unsupported; false when the answer is
// inconclusive (e.g. access denied).
func probeResult(err error, absentCodes ...string) (source.Status, bool) {
	switch {
	case err == nil:
		return source.StatusSupported, true
	case notImplemented(err):
		return source.StatusUnsupported, true
	case isCode(err, absentCodes...):
		return source.StatusSupported, true // the API exists, nothing configured
	}
	return "", false
}
