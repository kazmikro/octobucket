//go:build integration || realprovider

// Package itest holds integration tests that run against the local S3 stand
// (RustFS, deploy/rustfs) or, by overriding OCTO_TEST_* variables, against
// a real provider. Run with: go test -tags integration ./internal/itest/...
package itest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/itest/stand"
)

// StandProvider is the provider the tests connect to the stand as.
const StandProvider = "rustfs"

// User is a test identity provisioned by deploy/rustfs/seed.sh.
type User struct{ Key, Secret string }

type Env struct {
	Endpoint    string // plain HTTP endpoint
	TLSEndpoint string // HTTPS endpoint with self-signed cert
	CACert      string // path to the CA/cert of TLSEndpoint
	Region      string
	Root        User
	Users       map[string]User // admin, readonly, noaccess, scoped
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func RepoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

// LoadEnv returns the test environment (defaults match deploy/rustfs). The
// test is skipped, or in CI failed, when the S3 stand is not reachable.
func LoadEnv(t testing.TB) Env {
	t.Helper()
	e := envValues()
	stand.Require(t, stand.S3, "run `make rustfs-up`", func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.Endpoint+"/health", nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	})
	return e
}

func envValues() Env {
	return Env{
		Endpoint:    env("OCTO_TEST_S3_ENDPOINT", "http://127.0.0.1:19000"),
		TLSEndpoint: env("OCTO_TEST_S3_TLS_ENDPOINT", "https://127.0.0.1:19443"),
		CACert: env("OCTO_TEST_S3_CA",
			filepath.Join(RepoRoot(), "deploy", "rustfs", "certs", "public.crt")),
		Region: env("OCTO_TEST_S3_REGION", "us-east-1"),
		Root: User{
			Key:    env("OCTO_TEST_S3_KEY", "octoroot"),
			Secret: env("OCTO_TEST_S3_SECRET", "octoroot-secret-0001"),
		},
		Users: map[string]User{
			"admin":    {Key: "admin", Secret: "admin-secret-0001"},
			"readonly": {Key: "readonly", Secret: "readonly-secret-0001"},
			"noaccess": {Key: "noaccess", Secret: "noaccess-secret-0001"},
			"scoped":   {Key: "scoped", Secret: "scoped-secret-0001"},
		},
	}
}

type ClientOption interface {
	apply(*clientOptions)
}

type clientOptions struct {
	endpoint   string
	httpClient *http.Client
}

type endpointOption string

func (o endpointOption) apply(opts *clientOptions) { opts.endpoint = string(o) }

// WithEndpoint points the client at url instead of Env.Endpoint.
func WithEndpoint(url string) ClientOption { return endpointOption(url) }

type httpClientOption struct{ c *http.Client }

func (o httpClientOption) apply(opts *clientOptions) { opts.httpClient = o.c }

func WithHTTPClient(c *http.Client) ClientOption { return httpClientOption{c: c} }

// Client returns an S3 client for the given user (path-style addressing).
func (e Env) Client(u User, opts ...ClientOption) *s3.Client {
	o := clientOptions{endpoint: e.Endpoint}
	for _, opt := range opts {
		opt.apply(&o)
	}
	cfg := aws.Config{
		Region:      e.Region,
		Credentials: credentials.NewStaticCredentialsProvider(u.Key, u.Secret, ""),
	}
	if o.httpClient != nil {
		cfg.HTTPClient = o.httpClient
	}
	return s3.NewFromConfig(cfg, func(so *s3.Options) {
		so.BaseEndpoint = aws.String(o.endpoint)
		so.UsePathStyle = true
		so.RetryMaxAttempts = 1
	})
}

// HTTPClientWithCA trusts only the given PEM file.
func HTTPClientWithCA(t testing.TB, pemPath string) *http.Client {
	t.Helper()
	pem, err := os.ReadFile(pemPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", pemPath, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatalf("no certificates in %s", pemPath)
	}
	return &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}},
		Timeout:   10 * time.Second,
	}
}

// Ctx returns a context bounded by a generous per-test timeout.
func Ctx(t testing.TB) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

// ConnInput builds connection.create params for a user of the stand. Change its
// parts with Settings and Secrets.
func (e Env) ConnInput(name string, u User) map[string]any {
	return map[string]any{
		"name": name, "provider": StandProvider,
		"settings": map[string]any{
			"endpoint": e.Endpoint, "region": e.Region, "accessKeyId": u.Key, "pathStyle": true,
		},
		"secrets": map[string]any{"secretAccessKey": u.Secret},
	}
}

// TLSConnInput is ConnInput against TLSEndpoint, trusting its certificate.
func (e Env) TLSConnInput(t testing.TB, name string, u User) map[string]any {
	t.Helper()
	in := e.ConnInput(name, u)
	Settings(in)["endpoint"], Settings(in)["caCert"] = e.TLSEndpoint, e.CAPEM(t)
	return in
}

// CAPEM returns the certificate of TLSEndpoint.
func (e Env) CAPEM(t testing.TB) string {
	t.Helper()
	ca, err := os.ReadFile(e.CACert)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", e.CACert, err)
	}
	return string(ca)
}

// Settings are the settings of a draft built by ConnInput.
func Settings(in map[string]any) map[string]any {
	s, _ := in["settings"].(map[string]any)
	return s
}

// Secrets are the secrets of a draft built by ConnInput.
func Secrets(in map[string]any) map[string]any {
	s, _ := in["secrets"].(map[string]any)
	return s
}
