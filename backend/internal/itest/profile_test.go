//go:build integration

package itest

import (
	"fmt"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func TestProfile_ProbeAndPresets(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	// The capability methods of 0.1 made way for the profiles.
	for _, m := range []string{"provider.capabilities", "connection.capabilities"} {
		expectKind(t, m, b.Call(Ctx(t), m, map[string]string{"provider": "r2"}, nil),
			rpc.KindMethodNotFound)
	}

	// The stand (RustFS): matrix + probe → everything the UI needs is available
	conn := b.CreateConnection(t, e, e.Root)
	var live profile
	params := map[string]any{"connectionId": conn, "bucket": "seed-versioned"}
	if err := b.Call(Ctx(t), "connection.profile", params, &live); err != nil {
		t.Fatalf("connection.profile(seed-versioned): %v", err)
	}
	for _, id := range []string{"versioning", "objectLock", "policies", "multipartUploads"} {
		if f := live.feature(id); f.Status != "supported" || f.Source != "probe" {
			t.Errorf("connection.profile(seed-versioned) %s = %+v, want supported by probe", id, f)
		}
	}
	if f := live.feature("lifecycle"); f.Status != "supported" || f.Source != "probe" {
		t.Errorf("connection.profile(seed-versioned) lifecycle = %+v, want supported by probe", f)
	}
	// a "custom" connection to the same server starts unknown and is confirmed by the probe
	in := e.ConnInput("custom", e.Root)
	in["provider"] = "custom"
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
		t.Fatalf("connection.create(custom): %v", err)
	}
	var custom profile
	params = map[string]any{"connectionId": c.ID, "bucket": "seed-versioned"}
	if err := b.Call(Ctx(t), "connection.profile", params, &custom); err != nil {
		t.Fatalf("connection.profile(custom): %v", err)
	}
	if f := custom.feature("lifecycle"); f.Status != "supported" || f.Source != "probe" {
		t.Errorf("connection.profile(custom) lifecycle = %+v, want supported by probe", f)
	}
	if f := custom.feature("storageClasses"); f.Status != "unknown" {
		t.Errorf("connection.profile(custom) storageClasses = %+v, want unknown (not probeable)", f)
	}
	var presets struct {
		Items []struct {
			ID    string `json:"id"`
			Kind  string `json:"kind"`
			Badge string `json:"badge"`
			Form  []struct {
				ID string `json:"id"`
			} `json:"form"`
		}
	}
	if err := b.Call(Ctx(t), "provider.list", nil, &presets); err != nil {
		t.Fatalf("provider.list: %v", err)
	}
	ids := make([]string, 0, len(presets.Items))
	for _, p := range presets.Items {
		ids = append(ids, p.ID)
		if p.Kind != "s3" {
			continue // the ftp kind and the test kind of -debug-api (kinds_test.go, ftp_test.go)
		}
		var fields []string
		for _, f := range p.Form {
			fields = append(fields, f.ID)
		}
		if p.Badge == "" || !slices.Contains(fields, "endpoint") {
			t.Errorf("provider.list() %s = %+v, want a badge and an endpoint in the form", p.ID, p)
		}
		if p.ID == "r2" && !slices.Contains(fields, "params.accountId") {
			t.Errorf("provider.list() r2 form = %v, want the account ID", fields)
		}
	}
	wantIDs := []string{"hetzner", "aws", "r2", "b2", "minio", "rustfs", "custom", "ftpserver", "sftpserver", "testdir", "testpaths", "testtrust", "testsignin"}
	if diff := cmp.Diff(wantIDs, ids); diff != "" {
		t.Errorf("provider.list() ids mismatch (-want +got):\n%s", diff)
	}
}

// Profiles: what a client may do, decided by the backend alone.
func TestProfile_ProviderAndConnection(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)

	var r2 profile
	if err := b.Call(Ctx(t), "provider.profile", map[string]string{"provider": "r2"}, &r2); err != nil {
		t.Fatalf("provider.profile(r2): %v", err)
	}
	if r2.Kind != "s3" || r2.Provider.ID != "r2" || r2.Provider.Name.Key == "" {
		t.Fatalf("provider.profile(r2) = %+v, want an s3 profile of provider r2 with a name", r2)
	}
	if f := r2.feature("versioning"); f.Status != "unsupported" || f.Source != "matrix" || f.Params != nil {
		t.Errorf("provider.profile(r2) versioning = %+v, want unsupported by matrix, no params", f)
	}
	if f := r2.feature("policies"); f.Status != "unsupported" || f.Reason != "policiesViaApiTokens" {
		t.Errorf("provider.profile(r2) policies = %+v, want unsupported, policiesViaApiTokens", f)
	}
	if f := r2.feature("storageClasses"); f.Reason != "storageClassesSubset" ||
		fmt.Sprint(f.Params["classes"]) != "[STANDARD STANDARD_IA]" {
		t.Errorf("provider.profile(r2) storageClasses = %+v, "+
			"want storageClassesSubset of [STANDARD STANDARD_IA]", f)
	}
	if f := r2.feature("move"); f.Status != "unsupported" || f.Reason != "moveNeedsConditionalDelete" {
		t.Errorf("provider.profile(r2) move = %+v, want unsupported, moveNeedsConditionalDelete", f)
	}
	if f := r2.feature("syncKeys"); f.Status != "unsupported" || f.Reason != "keysForwardedOnRedirect" {
		t.Errorf("provider.profile(r2) syncKeys = %+v, want unsupported, keysForwardedOnRedirect", f)
	}
	if len(r2.Features) != 18 {
		t.Errorf("provider.profile(r2) = %d features, want 18: %+v", len(r2.Features), r2.Features)
	}
	var aws profile
	if err := b.Call(Ctx(t), "provider.profile", map[string]string{"provider": "aws"}, &aws); err != nil {
		t.Fatalf("provider.profile(aws): %v", err)
	}
	if f := aws.feature("move"); f.Status != "supported" {
		t.Errorf("provider.profile(aws) move = %+v, want supported", f)
	}
	expectKind(t, "provider.profile(nope)",
		b.Call(Ctx(t), "provider.profile", map[string]string{"provider": "nope"}, nil),
		rpc.KindInvalidParams)

	conn := b.CreateConnection(t, e, e.Root)
	var matrix profile
	err := b.Call(Ctx(t), "connection.profile", map[string]any{"connectionId": conn}, &matrix)
	if err != nil {
		t.Fatalf("connection.profile without a bucket: %v", err)
	}
	for _, f := range matrix.Features {
		if f.Source != "matrix" {
			t.Errorf("connection.profile without a bucket: feature %+v, want source matrix", f)
		}
	}
	if _, ok := matrix.feature("policies").Params["arn"]; ok {
		t.Errorf("connection.profile without a bucket: policies = %+v, want no arn",
			matrix.feature("policies"))
	}
	if matrix.Addressing != "buckets" {
		t.Errorf("connection.profile(stand).addressing = %q, want buckets", matrix.Addressing)
	}

	bucket := NewBucket(t, e.Client(e.Root), BucketOptions{Versioning: true})
	var prof profile
	err = b.Call(Ctx(t), "connection.profile",
		map[string]any{"connectionId": conn, "bucket": bucket}, &prof)
	if err != nil {
		t.Fatalf("connection.profile(%s): %v", bucket, err)
	}
	if prof.Provider.ID != StandProvider {
		t.Errorf("connection.profile(%s) provider = %+v, want %s", bucket, prof.Provider, StandProvider)
	}
	pol := prof.feature("policies")
	if pol.Status != "supported" || pol.Params["arn"] != "arn:aws:s3:::"+bucket ||
		pol.Params["customerKeyPolicy"] != true || pol.Params["delaySeconds"] != float64(0) {
		t.Errorf("connection.profile(%s) policies = %+v, want supported with the bucket ARN, "+
			"a customer key policy and no delay", bucket, pol)
	}
	lock := prof.feature("objectLock")
	if lock.Source != "probe" || fmt.Sprint(lock.Params["modes"]) != "[GOVERNANCE COMPLIANCE]" ||
		lock.Params["maxDays"] != float64(36500) || lock.Params["maxYears"] != float64(100) {
		t.Errorf("connection.profile(%s) objectLock = %+v, want probed, both modes, "+
			"36500 days and 100 years at most", bucket, lock)
	}
	lc := prof.feature("lifecycle")
	if lc.Status != "supported" || lc.Params["abortIncomplete"] != true || lc.Params["emptyByRules"] != true {
		t.Errorf("connection.profile(%s) lifecycle = %+v, want supported, abortIncomplete, emptyByRules",
			bucket, lc)
	}
	// The provider deletes on condition, but the bucket has versioning.
	if f := prof.feature("move"); f.Status != "unsupported" || f.Reason != "moveVersionedBucket" {
		t.Errorf("connection.profile(%s) move = %+v, want unsupported, moveVersionedBucket", bucket, f)
	}
	if f := prof.feature("versioning"); f.Status != "supported" || f.Params["canSuspend"] != true {
		t.Errorf("connection.profile(%s) versioning = %+v, want supported with canSuspend", bucket, f)
	}
	// Customer keys require TLS even when the server accepts them over HTTP.
	if f := prof.feature("sseC"); f.Status != "unsupported" || f.Source != "probe" ||
		f.Reason != "sseCHttpsOnly" {
		t.Errorf("connection.profile(%s) sseC = %+v, want unsupported by probe, sseCHttpsOnly",
			bucket, f)
	}

	var res testResult
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"id": conn}, &res); err != nil {
		t.Fatalf("connection.test(%s): %v", conn, err)
	}
	if f := res.Profile.feature("versioning"); f.Source != "probe" || res.Profile.Provider.ID != StandProvider {
		t.Errorf("connection.test(%s) profile = %+v, want %s with probed versioning", conn, res.Profile,
			StandProvider)
	}
	var raw map[string]any
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"id": conn}, &raw); err != nil {
		t.Fatalf("connection.test(%s): %v", conn, err)
	}
	if _, ok := raw["capabilities"]; ok {
		t.Errorf("connection.test(%s) = %v, want no capabilities field", conn, raw)
	}
}

// The probe refuses customer keys over plain HTTP (Octobucket sends them over
// TLS only) and leaves the documented value alone where they are accepted.
func TestProfile_CustomerKeysAreProbed(t *testing.T) {
	e := LoadEnv(t)
	v := newVaultEnv(t, BucketOptions{}) // a TLS connection
	plainConn := v.b.CreateConnection(t, e, e.Root)
	plainBucket := NewBucket(t, e.Client(e.Root), BucketOptions{})
	sseC := func(connID, bucket string) profileFeature {
		t.Helper()
		var prof profile
		err := v.b.Call(Ctx(t), "connection.profile",
			map[string]any{"connectionId": connID, "bucket": bucket, "fresh": true}, &prof)
		if err != nil {
			t.Fatalf("connection.profile(%s, fresh): %v", bucket, err)
		}
		return prof.feature("sseC")
	}

	if f := sseC(plainConn, plainBucket); f.Status != "unsupported" || f.Source != "probe" {
		t.Errorf("connection.profile() sseC over HTTP = %+v, want unsupported by probe", f)
	}
	if f := sseC(v.connID, v.bucket); f.Status != "supported" {
		t.Errorf("connection.profile() sseC over TLS = %+v, want supported", f)
	}
}
