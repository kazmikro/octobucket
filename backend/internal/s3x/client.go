// Package s3x wraps the AWS SDK for the operations octod exposes: client
// construction per connection, error classification, buckets, objects,
// versions, lifecycle rules, Object Lock, bucket policies and multipart
// uploads.
package s3x

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"maps"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

type ClientOptions struct {
	// MaxAttempts overrides the retry budget (0 = SDK default of 3).
	MaxAttempts int
	// Region overrides the connection region (the bucket's own region where
	// buckets are regional).
	Region string
	// BucketAge tells how long ago a bucket was created, for the provider's
	// FreshBucket quirk; nil when unknown.
	BucketAge BucketAgeFunc
}

// BucketAgeFunc returns the age of a bucket; false when it is not known.
type BucketAgeFunc func(bucket string) (time.Duration, bool)

// Clients caches one client per connection (and per bucket region where
// buckets are regional).
type Clients struct {
	conns     source.Connections
	providers *source.Registry

	mu      sync.Mutex
	clients map[string]*s3.Client // key: connID or connID/region
	regions map[string]string     // key: connID/bucket
	// created are the creation times of the buckets of a connection, as
	// last listed or created here.
	created map[string]map[string]time.Time // key: connID, bucket
	now     func() time.Time
	// gen counts invalidations per connection: a client built from settings
	// read before an edit must not be cached after it.
	gen       map[string]uint64
	snapshots map[string]*Clients
	// emptying is shared with the snapshots: a change through any of them
	// is seen by all.
	emptying *emptyingCache
	// afterLoad runs between reading the settings and caching (tests).
	afterLoad func()
}

// unlistedKeep is how long a bucket missing from listings is remembered
// after its creation (see SetBuckets).
const unlistedKeep = time.Hour

// defaultRegion is the SigV4 region when none is configured.
const defaultRegion = "us-east-1"

// DetailKindNotS3 marks the notImplemented error of an S3 method called on a
// connection of another kind.
const DetailKindNotS3 = "kindNotS3"

// KindNotS3Error is the error of an S3 method called on the connection
// named name, of another kind.
func KindNotS3Error(name string) *rpc.Error {
	e := rpc.Errorf(rpc.KindNotImplemented,
		"connection %q is not to S3 storage: S3 methods do not apply", name)
	e.Data.Detail = DetailKindNotS3
	return e
}

// HTTPClient builds the transport honouring the connection's TLS settings.
func HTTPClient(c s3kind.Settings) (*http.Client, error) {
	tr := baseTransport()
	tr.DialContext = (&net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = 2 * time.Minute
	tr.MaxIdleConnsPerHost = 32

	tc := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.CACert != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		certs, err := s3kind.ParseCACert(c.CACert)
		if err != nil {
			return nil, fmt.Errorf("CA certificate: %w", err)
		}
		for _, cert := range certs {
			pool.AddCert(cert)
		}
		tc.RootCAs = pool
	}
	if c.InsecureTLS {
		tc.InsecureSkipVerify = true //nolint:gosec // explicit user opt-in, shown as a warning in the UI
	}
	tr.TLSClientConfig = tc
	return &http.Client{Transport: customerKeyTransport{tr}, CheckRedirect: func(
		req *http.Request, via []*http.Request,
	) error {
		if len(via) > 0 && hasCustomerKey(via[0]) {
			// A redirect can cross trust boundaries even when both URLs use TLS.
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		return nil
	}}, nil
}

func NewClient(
	q s3kind.Quirks, c s3kind.Settings, s s3kind.Secrets, o ClientOptions,
) (*s3.Client, error) {
	hc, err := HTTPClient(c)
	if err != nil {
		return nil, err
	}
	region := c.Region
	if o.Region != "" {
		region = o.Region
	}
	if region == "" {
		region = defaultRegion
	}
	cfg := aws.Config{
		Region: region,
		Credentials: credentials.NewStaticCredentialsProvider(
			c.AccessKeyID, s.SecretAccessKey.Reveal(), s.SessionToken.Reveal()),
		HTTPClient: hc,
	}
	return s3.NewFromConfig(cfg, func(so *s3.Options) {
		if c.Endpoint != "" {
			so.BaseEndpoint = aws.String(c.Endpoint)
		}
		so.UsePathStyle = c.PathStyle
		q.ConfigureClient(so)
		so.APIOptions = append(so.APIOptions, classifyErrors(q),
			retryFreshBucketHead(q, o.BucketAge))
		if o.MaxAttempts > 0 {
			so.RetryMaxAttempts = o.MaxAttempts
		}
	}), nil
}

// NewClients reads the saved connections through conns: their settings
// for every call, their secrets only to build a client. Invalidate is to be
// called when a connection changes (Runtime.Forget).
func NewClients(conns source.Connections, providers *source.Registry) *Clients {
	return &Clients{
		conns:     conns,
		snapshots: make(map[string]*Clients),
		providers: providers,
		clients:   make(map[string]*s3.Client),
		regions:   make(map[string]string),
		created:   make(map[string]map[string]time.Time),
		gen:       make(map[string]uint64),
		now:       time.Now,
		emptying:  newEmptyingCache(time.Now),
	}
}

// Invalidate drops cached clients of a connection (after edit/delete).
func (cl *Clients) Invalidate(connID string) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	cl.gen[connID]++
	delete(cl.snapshots, connID)
	for k := range cl.clients {
		if k == connID || strings.HasPrefix(k, connID+"/") {
			delete(cl.clients, k)
		}
	}
	for k := range cl.regions {
		if strings.HasPrefix(k, connID+"/") {
			delete(cl.regions, k)
		}
	}
	delete(cl.created, connID)
	cl.emptying.forget(connID, "")
}

// forgetEmptying drops what is known of the emptying of a bucket, after a
// change of its rules or its deletion.
func (cl *Clients) forgetEmptying(connID, bucket string) { cl.emptying.forget(connID, bucket) }

// SetBuckets records the creation times of a connection's buckets from a
// full listing, replacing what was known: a bucket deleted elsewhere is
// forgotten, one created again elsewhere gets its new time. A bucket missing
// from the list but created less than unlistedKeep ago stays: a fresh bucket
// can be missing from listings for a while.
func (cl *Clients) SetBuckets(connID string, list []Bucket) {
	m := make(map[string]time.Time, len(list))
	for _, b := range list {
		if !b.Created.IsZero() {
			m[b.Name] = b.Created
		}
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()
	now := cl.now()
	for name, created := range cl.created[connID] {
		if _, listed := m[name]; !listed && now.Sub(created) < unlistedKeep {
			m[name] = created
		}
	}
	cl.created[connID] = m
}

// AddBucket records a bucket just created through the connection, as of now.
func (cl *Clients) AddBucket(connID, name string) Bucket {
	b := Bucket{Name: name, Created: cl.now().UTC()}
	cl.mu.Lock()
	defer cl.mu.Unlock()
	m := cl.created[connID]
	if m == nil {
		m = make(map[string]time.Time)
		cl.created[connID] = m
	}
	m[name] = b.Created
	return b
}

func (cl *Clients) bucketAge(connID string) BucketAgeFunc {
	return func(bucket string) (time.Duration, bool) {
		cl.mu.Lock()
		created, ok := cl.created[connID][bucket]
		cl.mu.Unlock()
		if !ok {
			return 0, false
		}
		return cl.now().Sub(created), true
	}
}

// For returns the connection-level client (bucket listing, create) and the
// connection's settings.
func (cl *Clients) For(ctx context.Context, connID string) (*s3.Client, s3kind.Settings, error) {
	client, c, err := cl.build(ctx, connID, "")
	return client, c.settings, err
}

// BucketRegion returns the region a bucket must be signed for: its own
// (looked up once, cached) where buckets are regional, else the connection
// region.
func (cl *Clients) BucketRegion(ctx context.Context, connID, bucket string) (string, error) {
	client, c, err := cl.build(ctx, connID, "")
	if err != nil {
		return "", err
	}
	if !c.provider.Quirks().RegionalBuckets() {
		if c.settings.Region == "" {
			return defaultRegion, nil
		}
		return c.settings.Region, nil
	}
	rkey := connID + "/" + bucket
	if region, ok := cl.cachedRegion(rkey); ok {
		return region, nil
	}
	gen := cl.generation(connID)
	region, err := manager.GetBucketRegion(ctx, client, bucket)
	if err != nil {
		return "", MapError(err)
	}
	cl.storeRegion(connID, gen, rkey, region)
	return region, nil
}

func (cl *Clients) ForBucket(ctx context.Context, connID, bucket string) (*s3.Client, error) {
	region, err := cl.BucketRegion(ctx, connID, bucket)
	if err != nil {
		return nil, err
	}
	client, _, err := cl.build(ctx, connID, region)
	return client, err
}

type s3Conn struct {
	provider s3kind.Provider
	settings s3kind.Settings
}

func (cl *Clients) lookup(connID string) (s3Conn, error) {
	c, err := cl.conns.Saved(connID)
	if err != nil {
		return s3Conn{}, err
	}
	p, ok := c.Provider.(s3kind.Provider)
	if !ok {
		return s3Conn{}, KindNotS3Error(c.Name)
	}
	s, err := s3kind.DecodeSettings(c.Settings)
	if err != nil {
		return s3Conn{}, rpc.Errorf(rpc.KindInternal, "connection %q: %v", c.Name, err)
	}
	return s3Conn{provider: p, settings: s}, nil
}

func (cl *Clients) build(
	ctx context.Context, connID, region string,
) (*s3.Client, s3Conn, error) {
	gen := cl.generation(connID)
	c, err := cl.lookup(connID)
	if err != nil {
		return nil, c, err
	}
	key := connID
	if region != "" && region != c.settings.Region {
		key = connID + "/" + region
	} else {
		region = ""
	}
	if client := cl.cachedClient(key); client != nil {
		return client, c, nil
	}
	t, err := cl.conns.Target(ctx, connID)
	if err != nil {
		return nil, c, err
	}
	client, err := NewClient(c.provider.Quirks(), c.settings, s3kind.SecretsOf(t.Secrets),
		ClientOptions{Region: region, BucketAge: cl.bucketAge(connID)})
	if err != nil {
		return nil, c, err
	}
	if cl.afterLoad != nil {
		cl.afterLoad()
	}
	cl.storeClient(connID, gen, key, client)
	return client, c, nil
}

func (cl *Clients) generation(connID string) uint64 {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	return cl.gen[connID]
}

func (cl *Clients) cachedClient(key string) *s3.Client {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	return cl.clients[key]
}

func (cl *Clients) cachedRegion(rkey string) (string, bool) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	region, ok := cl.regions[rkey]
	return region, ok
}

// storeClient caches client unless the connection changed since gen was
// read; such a client is used once and not cached.
func (cl *Clients) storeClient(connID string, gen uint64, key string, client *s3.Client) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.gen[connID] == gen {
		cl.clients[key] = client
	}
}

func (cl *Clients) storeRegion(connID string, gen uint64, rkey, region string) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.gen[connID] == gen {
		cl.regions[rkey] = region
	}
}

// baseTransport clones http.DefaultTransport, or builds an equivalent when
// something (instrumentation, tests) has replaced it with another type.
func baseTransport() *http.Transport {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// snapshot shares clients among operations bound to the same immutable
// target. An edit invalidates the cache without redirecting pending work.
func (cl *Clients) snapshot(t source.Target) *Clients {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	fixed := cl.snapshots[t.ConnID]
	if fixed != nil {
		prev := fixed.conns.(fixedConnection).target
		if prev.Provider.ID() != t.Provider.ID() || !bytes.Equal(prev.Settings, t.Settings) || !maps.Equal(prev.Secrets, t.Secrets) {
			fixed = nil
		}
	}
	if fixed == nil {
		fixed = NewClients(fixedConnection{t}, cl.providers)
		fixed.emptying = cl.emptying
		cl.snapshots[t.ConnID] = fixed
	}
	fixed.mu.Lock()
	fixed.created[t.ConnID] = maps.Clone(cl.created[t.ConnID])
	fixed.mu.Unlock()
	return fixed
}
