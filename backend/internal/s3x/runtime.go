package s3x

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

type Runtime struct {
	clients *Clients
}

var (
	_ source.Runtime      = Runtime{}
	_ source.BucketProber = Runtime{}
	_ source.Forgetter    = Runtime{}
)

// NewRuntime reaches saved connections through the cached clients of cl.
func NewRuntime(cl *Clients) Runtime { return Runtime{clients: cl} }

// Problems are the codes the runtime sends, for the test that every code has
// a text in the clients.
func (Runtime) Problems() []string {
	out := []string{
		DetailKindNotS3, DetailBucketNotFound, problemJobKeyRedirect, DetailBucketEmptying,
		DetailEmptyingUnchecked,
		DetailWriteUnconfirmed, DetailLockUnknown,
	}
	for _, codes := range [][]string{
		RuleProblems(), VersioningProblems(), PolicyProblems(), LockedDetails(), RetentionProblems(),
		RevisionProblems(), source.RestoreSkipReasons(), BucketProblems(), PolicyRiskCodes(),
		KeyGrantProblems(),
		UploadProblems(),
	} {
		out = append(out, codes...)
	}
	return out
}

// Forget drops the cached clients, regions and bucket ages of a connection.
func (r Runtime) Forget(connID string) { r.clients.Invalidate(connID) }

// ProbeBucket merges the matrix with a probe of the bucket and adds the
// params of the bucket (its ARN in its region).
func (r Runtime) ProbeBucket(
	ctx context.Context, connID, bucket string, matrix []source.Feature,
) ([]source.Feature, error) {
	bc, err := r.clients.ForBucket(ctx, connID, bucket)
	if err != nil {
		return nil, err
	}
	region, err := r.clients.BucketRegion(ctx, connID, bucket)
	if err != nil {
		return nil, err
	}
	q, err := r.clients.Quirks(connID)
	if err != nil {
		return nil, err
	}
	merged := source.Merge(matrix, Probe(ctx, bc, bucket))
	// Set rather than merged: an unknown answer replaces the matrix's too.
	if f, ok := moveOfBucket(ctx, bc, bucket, merged); ok {
		merged[slices.IndexFunc(merged, func(m source.Feature) bool { return m.ID == f.ID })] = f
	}
	return s3kind.WithParams(merged, q, BucketARN(q, bucket, region)), nil
}

// moveOfBucket is the move entry of a bucket where the provider can move:
// CheckMoveSource refuses every move out of a bucket that has or had
// versioning, so its profile does not offer one. Versioning that cannot be
// read leaves it unknown: offered, and copy.check decides.
func moveOfBucket(
	ctx context.Context, c *s3.Client, bucket string, features []source.Feature,
) (source.Feature, bool) {
	i := slices.IndexFunc(features, func(f source.Feature) bool { return f.ID == source.FeatureMove })
	if i < 0 || features[i].Status == source.StatusUnsupported {
		return source.Feature{}, false
	}
	v, err := c.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: aws.String(bucket)})
	switch {
	case err == nil && v.Status == "":
		return source.Feature{}, false
	case err == nil:
		return source.Feature{ID: source.FeatureMove, Status: source.StatusUnsupported,
			Reason: source.ReasonMoveVersioned, Source: source.OriginProbe}, true
	case notImplemented(err):
		return source.Feature{}, false
	}
	return source.Feature{ID: source.FeatureMove, Status: source.StatusUnknown,
		Source: source.OriginProbe}, true
}

// Timeouts of a connection test: the whole test, and the probe of the first
// bucket within it.
const (
	testTimeout  = 15 * time.Second
	probeTimeout = 5 * time.Second
)

// Test lists the buckets once, without retries, and probes the first one.
func (r Runtime) Test(ctx context.Context, t source.Target) (source.TestResult, error) {
	p, s, err := s3Target(t)
	if err != nil {
		return source.TestResult{}, err
	}
	client, err := NewClient(p.Quirks(), s, s3kind.SecretsOf(t.Secrets), ClientOptions{MaxAttempts: 1})
	if err != nil {
		return source.TestResult{}, MapError(err)
	}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	start := time.Now()
	out, err := client.ListBuckets(ctx, &s3.ListBucketsInput{})
	if err != nil {
		return source.TestResult{}, MapError(err)
	}
	n := len(out.Buckets)
	res := source.TestResult{
		Latency:     time.Since(start),
		BucketCount: &n,
		Warnings:    []string{},
	}
	if s.InsecureTLS {
		res.Warnings = append(res.Warnings, "insecureTls")
	}
	features, ok := r.clients.providers.Matrix(p.ID())
	if !ok {
		return source.TestResult{}, rpc.InvalidParamsf("unknown provider %q", p.ID())
	}
	if n > 0 {
		// Inconclusive answers (e.g. a bucket in another region) keep the matrix value.
		pctx, pcancel := context.WithTimeout(ctx, probeTimeout)
		defer pcancel()
		features = source.Merge(features, Probe(pctx, client, aws.ToString(out.Buckets[0].Name)))
	}
	// No bucket params: the first bucket stands for the connection here.
	if n == 0 && !customerKeysOverTLS(s.Endpoint) {
		features = source.Merge(features, []source.Feature{customerKeysNeedTLS()})
	}
	res.Features = s3kind.WithParams(features, p.Quirks(), "")
	return res, nil
}

const problemJobKeyRedirect = "jobSseCUnsafeRedirect"

// The external S3 transport follows redirects with the customer key headers.
// Native object operations enforce the HTTPS origin in our own client.
func (Runtime) CheckRemoteKey(field string) error {
	return rpc.Problemf(field, problemJobKeyRedirect,
		"rclone can forward a customer key on a redirect; use the file browser to copy, upload or download encrypted objects")
}

// Remote is rclone's s3 backend for a bucket of the target, signed for the
// bucket's region.
func (r Runtime) Remote(
	ctx context.Context, t source.Target, loc source.Location,
) (source.Remote, error) {
	p, s, err := s3Target(t)
	if err != nil {
		return source.Remote{}, err
	}
	if !loc.CustomerKey.IsEmpty() {
		return source.Remote{}, r.CheckRemoteKey("keyId")
	}
	sec := s3kind.SecretsOf(t.Secrets)
	region, err := r.region(ctx, t, p, s, sec, loc.Bucket)
	if err != nil {
		return source.Remote{}, err
	}
	cfg := map[string]string{
		"TYPE":              "s3",
		"PROVIDER":          p.Quirks().RcloneProvider(),
		"ENV_AUTH":          "false",
		"ACCESS_KEY_ID":     s.AccessKeyID,
		"SECRET_ACCESS_KEY": sec.SecretAccessKey.Reveal(),
		"REGION":            region,
		"FORCE_PATH_STYLE":  strconv.FormatBool(s.PathStyle),
		"NO_CHECK_BUCKET":   "true",
	}
	if !sec.SessionToken.IsEmpty() {
		cfg["SESSION_TOKEN"] = sec.SessionToken.Reveal()
	}
	if s.Endpoint != "" {
		cfg["ENDPOINT"] = s.Endpoint
	}
	secrets := []creds.Secret{sec.SecretAccessKey, sec.SessionToken}
	if s.InsecureTLS {
		// The s3 backend has no option of its own; rclone's global one, set
		// for this remote only, leaves the other side of a job verified.
		cfg["OVERRIDE.NO_CHECK_CERTIFICATE"] = "true"
	}
	rm := source.Remote{
		Config:  cfg,
		Path:    loc.Bucket + "/" + loc.Prefix,
		Secrets: secrets,
	}
	if s.CACert != "" {
		rm.CACerts = []string{s.CACert}
	}
	return rm, nil
}

// region is the region requests to bucket are signed for: through the
// cache for a saved connection.
func (r Runtime) region(
	ctx context.Context, t source.Target, p s3kind.Provider, s s3kind.Settings,
	sec s3kind.Secrets, bucket string,
) (string, error) {
	if t.ConnID != "" {
		return r.clients.BucketRegion(ctx, t.ConnID, bucket)
	}
	if !p.Quirks().RegionalBuckets() {
		if s.Region == "" {
			return defaultRegion, nil
		}
		return s.Region, nil
	}
	client, err := NewClient(p.Quirks(), s, sec, ClientOptions{})
	if err != nil {
		return "", MapError(err)
	}
	region, err := manager.GetBucketRegion(ctx, client, bucket)
	if err != nil {
		return "", MapError(err)
	}
	return region, nil
}

func s3Target(t source.Target) (s3kind.Provider, s3kind.Settings, error) {
	p, ok := t.Provider.(s3kind.Provider)
	if !ok {
		e := rpc.Errorf(rpc.KindNotImplemented, "provider %s is not of the S3 kind", t.Provider.ID())
		e.Data.Detail = DetailKindNotS3
		return nil, s3kind.Settings{}, e
	}
	s, err := s3kind.DecodeSettings(t.Settings)
	if err != nil {
		return nil, s3kind.Settings{}, rpc.InvalidParamsf("%v", err)
	}
	return p, s, nil
}
