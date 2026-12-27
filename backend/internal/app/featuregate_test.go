package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/provider/r2"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

// readMethods are the methods of S3 that need no feature: they only read
// what a bucket has, which clients show whatever the profile says.
var readMethods = []string{
	s3x.MethodBucketInfo, s3x.MethodGetObjectLock, s3x.MethodGetRetention, s3x.MethodGetLifecycle,
	s3x.MethodEmptyState, s3x.MethodGetPolicy, s3x.MethodListUploads,
}

// methodParams are valid params of each method of S3 that needs a feature,
// besides the connection and the bucket.
var methodParams = map[string]string{
	s3x.MethodCheckLockDefault:     `"mode":"COMPLIANCE","days":5`,
	s3x.MethodSetObjectLockDefault: `"mode":"COMPLIANCE","days":5`,
	s3x.MethodCheckRetention:       `"key":"k","mode":"COMPLIANCE","days":5`,
	s3x.MethodPutRetention:         `"key":"k","mode":"COMPLIANCE","days":5`,
	s3x.MethodSetLegalHold:         `"key":"k","on":true`,
	s3x.MethodDeleteVersionBypass:  `"key":"k","versionId":"v"`,
	s3x.MethodSetVersioning:        `"status":"Enabled"`,
	s3x.MethodPutLifecycle:         `"rules":[]`,
	s3x.MethodDeleteLifecycle:      ``,
	s3x.MethodCheckLifecycleRule:   `"rule":{}`,
	s3x.MethodScheduleEmpty:        ``,
	s3x.MethodCancelEmpty:          ``,
	s3x.MethodPutPolicy:            `"policy":"{\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"s3:GetObject\",\"Resource\":\"arn:aws:s3:::b/*\"}]}"`,
	s3x.MethodCheckPolicy:          `"policy":"{\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"s3:GetObject\",\"Resource\":\"arn:aws:s3:::b/*\"}]}"`,
	s3x.MethodPolicyTemplates:      ``,
	s3x.MethodDeletePolicy:         ``,
	s3x.MethodKeyGrants:            `"policy":""`,
	s3x.MethodCheckKeyGrant:        `"values":{"project":"1","accessKey":"K"},"level":"read"`,
	s3x.MethodAddKeyGrant:          `"policy":"","values":{"project":"1","accessKey":"K"},"level":"read"`,
	s3x.MethodRemoveKeyGrant:       `"policy":"","principal":"p"`,
	s3x.MethodPlanAbortUploads:     `"olderThanDays":1`,
	s3x.MethodAbortUploads:         `"olderThanDays":1`,
}

func s3Methods(t *testing.T, reg *source.Registry) (source.MethodsRuntime, []source.Method) {
	t.Helper()
	m, err := conn.Open(t.TempDir(), creds.NewMemory(), reg)
	if err != nil {
		t.Fatalf("conn.Open: %v", err)
	}
	if err := reg.Start(source.Env{Conns: m}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	return methodsOfS3(t, reg)
}

func methodsOfS3(t *testing.T, reg *source.Registry) (source.MethodsRuntime, []source.Method) {
	t.Helper()
	rt, ok := reg.Runtime(s3kind.KindID)
	mr, isMethods := rt.(source.MethodsRuntime)
	if !ok || !isMethods {
		t.Fatalf("the runtime of %s brings no methods", s3kind.KindID)
	}
	return mr, mr.Methods()
}

// A new method of S3 must say which feature it needs, or be listed as a read.
func TestEveryMethodOfS3IsClassified(t *testing.T) {
	_, ms := s3Methods(t, builtin.DebugRegistry())
	for _, m := range ms {
		_, hasParams := methodParams[m.Name]
		isRead := slices.Contains(readMethods, m.Name)
		switch {
		case m.Feature != "" && isRead:
			t.Errorf("method %s is listed as a read but needs %s", m.Name, m.Feature)
		case m.Feature == "" && !isRead:
			t.Errorf("method %s needs no feature and is not a listed read: give it its feature or list it", m.Name)
		case m.Feature != "" && !hasParams:
			t.Errorf("method %s needs %s but has no params in methodParams", m.Name, m.Feature)
		}
	}
}

// For every provider of S3 and every feature its matrix lists as
// unsupported, the methods that need it refuse with featureUnsupported,
// before any request; a feature that is not unsupported is not refused.
func TestMethodsOfS3FollowTheProfile(t *testing.T) {
	reg := builtin.DebugRegistry()
	m, err := conn.Open(t.TempDir(), creds.NewMemory(), reg)
	if err != nil {
		t.Fatalf("conn.Open: %v", err)
	}
	if err := reg.Start(source.Env{Conns: m}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	mr, ms := methodsOfS3(t, reg)
	secret := "secret"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, p := range reg.Providers() {
		if p.Kind() != s3kind.KindID {
			continue
		}
		settings := `{"endpoint":"http://127.0.0.1:1","accessKeyId":"AK","region":"us-east-1","pathStyle":true}`
		if p.ID() == r2.ID {
			settings = `{"accessKeyId":"AK","params":{"accountId":"0123456789abcdef0123456789abcdef"}}`
		}
		c, err := m.Create(t.Context(), conn.Input{Name: p.ID(), Provider: p.ID(),
			Settings: json.RawMessage(settings),
			Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}})
		if err != nil {
			t.Fatalf("Create(%s): %v", p.ID(), err)
		}
		matrix, _ := reg.Matrix(p.ID())
		for _, method := range ms {
			if method.Feature == "" {
				continue
			}
			h := kindMethod(s3kind.KindID, mr, method, reg, m, nil)
			params := json.RawMessage(fmt.Sprintf(`{"connectionId":%q,"bucket":"b"%s}`, c.ID,
				withComma(methodParams[method.Name])))
			_, err := h(ctx, params)
			unsupported := slices.ContainsFunc(matrix, func(f source.Feature) bool {
				return f.ID == method.Feature && f.Status == source.StatusUnsupported
			})
			var e *rpc.Error
			refused := err != nil && errors.As(err, &e) && e.Data.Detail == storage.DetailFeatureUnsupported
			if refused != unsupported {
				t.Errorf("%s on %s (%s unsupported = %v): featureUnsupported = %v (error %v), want %v",
					method.Name, p.ID(), method.Feature, unsupported, refused, err, unsupported)
				continue
			}
			if refused && e.Data.Params[storage.ParamFeature] != string(method.Feature) {
				t.Errorf("%s on %s: params.feature = %v, want %s", method.Name, p.ID(),
					e.Data.Params[storage.ParamFeature], method.Feature)
			}
		}
	}
}

func withComma(s string) string {
	if s == "" {
		return ""
	}
	return "," + s
}
