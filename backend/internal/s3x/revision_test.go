package s3x

import (
	"fmt"
	"net/http"
	"testing"

	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/s3kind"
)

func noPolicy(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNotFound)
	fmt.Fprint(w, `<?xml version="1.0"?><Error><Code>NoSuchBucketPolicy</Code>`+
		`<Message>The bucket policy does not exist</Message></Error>`)
}

func policyWith(doc string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, doc) }
}

const (
	storedPolicy   = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject"}]}`
	reformatPolicy = "{\n  \"Statement\": [ { \"Action\": \"s3:GetObject\", \"Effect\": \"Allow\" } ],\n" +
		"  \"Version\": \"2012-10-17\"\n}"
)

func TestReadLifecycleRevision(t *testing.T) {
	tests := []struct {
		name    string
		give    http.HandlerFunc
		wantSet bool
	}{
		{"no configuration", noLifecycle, false},
		{"one rule", lifecycleWith("tmp"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeS3{script: []http.HandlerFunc{tt.give}}
			got, err := ReadLifecycle(t.Context(), newFakeClientOf(t, f, minio.ID), "b")
			if err != nil {
				t.Fatalf("ReadLifecycle(): %v", err)
			}
			if got.Revision == "" {
				t.Fatal("ReadLifecycle() revision is empty")
			}
			if isNone := got.Revision == lifecycleRevision(nil); isNone == tt.wantSet {
				t.Errorf("ReadLifecycle() revision %q is the one of no rules: %v, want %v",
					got.Revision, isNone, !tt.wantSet)
			}
		})
	}
}

func TestSaveLifecycleRevision(t *testing.T) {
	stored := lifecycleRevision([]LifecycleRule{{
		ID: "tmp", Enabled: true, Prefix: "tmp/", ExpirationDays: 1,
	}})
	none := lifecycleRevision(nil)
	tests := []struct {
		name      string
		giveRead  http.HandlerFunc
		giveBase  string
		giveRules []LifecycleRule
		wantErr   string
		wantCalls int
		wantRev   string
	}{
		{"matches the stored rules", lifecycleWith("tmp"), stored, tmpRule, "", 3, stored},
		{"rules changed elsewhere", lifecycleWith("tmp"), none, tmpRule,
			"conflict::" + LifecycleChanged, 1, ""},
		{"nothing loaded", lifecycleWith("tmp"), "", tmpRule, "conflict::" + LifecycleChanged, 1, ""},
		{"nothing loaded, no rules sent", lifecycleWith("tmp"), "", nil,
			"conflict::" + LifecycleChanged, 1, ""},
		{"no configuration", noLifecycle, none, tmpRule, "", 3, stored},
		{"deleting all rules", lifecycleWith("tmp"), stored, nil, "", 2, none},
		{"deleting what is not there", noLifecycle, none, nil, "", 2, none},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeS3{script: []http.HandlerFunc{tt.giveRead, ok, lifecycleWith("tmp")}}
			got, err := SaveLifecycle(t.Context(), newFakeClientOf(t, f, minio.ID), s3kind.Default{},
				"b", tt.giveBase, tt.giveRules)
			if kd := kindDetail(err); kd != tt.wantErr {
				t.Fatalf("SaveLifecycle() error = %v (%q), want %q", err, kd, tt.wantErr)
			}
			if f.calls != tt.wantCalls {
				t.Errorf("SaveLifecycle() made %d requests, want %d", f.calls, tt.wantCalls)
			}
			if got.Revision != tt.wantRev {
				t.Errorf("SaveLifecycle() revision = %q, want %q", got.Revision, tt.wantRev)
			}
		})
	}
}

// The emptying rules are written by the backend itself, without a revision.
func TestCancelEmptyNeedsNoRevision(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{lifecycleWith(EmptyRulePrefix + "2026-01-01"), ok}}
	if err := CancelEmpty(t.Context(), newFakeClientOf(t, f, minio.ID), "b"); err != nil {
		t.Fatalf("CancelEmpty(): %v", err)
	}
	if f.calls != 2 {
		t.Errorf("CancelEmpty() made %d requests, want 2", f.calls)
	}
}

func TestPolicyRevision(t *testing.T) {
	const (
		twoActions  = `{"Statement":[{"Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"]}]}`
		swapped     = `{"Statement":[{"Action":["s3:ListBucket","s3:GetObject"],"Effect":"Allow"}]}`
		listOfOne   = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject"]}]}`
		otherAction = `{"Statement":[{"Effect":"Allow","Action":["s3:GetObject","s3:PutObject"]}]}`
	)
	tests := []struct {
		name      string
		giveA     string
		giveB     string
		wantEqual bool
	}{
		{"another layout", storedPolicy, reformatPolicy, true},
		{"lists in another order", twoActions, swapped, true},
		{"a list of one item", storedPolicy, listOfOne, true},
		{"another action", twoActions, otherAction, false},
		{"no policy", storedPolicy, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := policyRevision(tt.giveA) == policyRevision(tt.giveB); got != tt.wantEqual {
				t.Errorf("policyRevision(%q) == policyRevision(%q) is %v, want %v",
					tt.giveA, tt.giveB, got, tt.wantEqual)
			}
		})
	}
}

func TestPutPolicyRevision(t *testing.T) {
	tests := []struct {
		name      string
		giveRead  http.HandlerFunc
		giveBase  string
		wantErr   string
		wantCalls int
	}{
		{"no policy", noPolicy, policyRevision(""), "", 3},
		{"matches the stored policy", policyWith(reformatPolicy), policyRevision(storedPolicy), "", 3},
		{"policy changed elsewhere", policyWith(storedPolicy), policyRevision(""),
			"conflict::" + PolicyChanged, 1},
		{"nothing loaded", noPolicy, "", "conflict::" + PolicyChanged, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeS3{script: []http.HandlerFunc{tt.giveRead, ok, policyWith(storedPolicy)}}
			got, err := PutPolicy(t.Context(), newFakeClientOf(t, f, minio.ID), "b", tt.giveBase,
				storedPolicy)
			if kd := kindDetail(err); kd != tt.wantErr {
				t.Fatalf("PutPolicy() error = %v (%q), want %q", err, kd, tt.wantErr)
			}
			if f.calls != tt.wantCalls {
				t.Errorf("PutPolicy() made %d requests, want %d", f.calls, tt.wantCalls)
			}
			if err == nil && got != policyRevision(storedPolicy) {
				t.Errorf("PutPolicy() revision = %q, want the one of the policy read back", got)
			}
		})
	}
}

func TestDeletePolicyRevision(t *testing.T) {
	tests := []struct {
		name      string
		giveRead  http.HandlerFunc
		giveBase  string
		wantErr   string
		wantCalls int
	}{
		{"matches the stored policy", policyWith(storedPolicy), policyRevision(storedPolicy), "", 2},
		{"no policy", noPolicy, policyRevision(""), "", 2},
		{"policy changed elsewhere", policyWith(storedPolicy), policyRevision(""),
			"conflict::" + PolicyChanged, 1},
		{"nothing loaded", policyWith(storedPolicy), "", "conflict::" + PolicyChanged, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeS3{script: []http.HandlerFunc{tt.giveRead, ok}}
			got, err := DeletePolicy(t.Context(), newFakeClientOf(t, f, minio.ID), "b", tt.giveBase)
			if kd := kindDetail(err); kd != tt.wantErr {
				t.Fatalf("DeletePolicy() error = %v (%q), want %q", err, kd, tt.wantErr)
			}
			if f.calls != tt.wantCalls {
				t.Errorf("DeletePolicy() made %d requests, want %d", f.calls, tt.wantCalls)
			}
			if err == nil && got != policyRevision("") {
				t.Errorf("DeletePolicy() revision = %q, want the one of no policy", got)
			}
		})
	}
}
