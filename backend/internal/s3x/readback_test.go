package s3x

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	awsprovider "octobucket/backend/internal/provider/aws"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/s3kind"
)

// waits is a provider that reads a configuration back after the given delays.
type waits struct {
	s3kind.Default

	delays []time.Duration
}

func (w waits) ReadBackDelays() []time.Duration { return w.delays }

func noLifecycle(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNotFound)
	fmt.Fprint(w, `<?xml version="1.0"?><Error><Code>NoSuchLifecycleConfiguration</Code>`+
		`<Message>The lifecycle configuration does not exist</Message></Error>`)
}

func lifecycleWith(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `<?xml version="1.0"?><LifecycleConfiguration><Rule><ID>%s</ID>`+
			`<Filter><Prefix>tmp/</Prefix></Filter><Status>Enabled</Status>`+
			`<Expiration><Days>1</Days></Expiration></Rule></LifecycleConfiguration>`, id)
	}
}

var tmpRule = []LifecycleRule{{ID: "tmp", Enabled: true, Prefix: "tmp/", ExpirationDays: 1}}

// Reading the current configuration, the write, then reading back.
func TestSaveLifecycleWaitsForTheWrite(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{noLifecycle, ok, noLifecycle, lifecycleWith("tmp")}}
	q := waits{delays: []time.Duration{0}}
	saved, err := SaveLifecycle(t.Context(), newFakeClientOf(t, f, awsprovider.ID), q, "b", lifecycleRevision(nil), tmpRule)
	if err != nil {
		t.Fatalf("SaveLifecycle(): %v", err)
	}
	warnings := saved.Warnings
	if len(warnings) != 0 {
		t.Errorf("SaveLifecycle() warnings = %q, want none", warnings)
	}
	if f.calls != 4 {
		t.Errorf("SaveLifecycle() made %d requests, want 4", f.calls)
	}
}

func TestSaveLifecycleReportsARuleThatStaysAway(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{noLifecycle, ok, noLifecycle}}
	q := waits{delays: []time.Duration{0, 0}}
	saved, err := SaveLifecycle(t.Context(), newFakeClientOf(t, f, awsprovider.ID), q, "b", lifecycleRevision(nil), tmpRule)
	if err != nil {
		t.Fatalf("SaveLifecycle(): %v", err)
	}
	warnings := saved.Warnings
	if len(warnings) != 1 || !strings.Contains(warnings[0], "not kept") {
		t.Errorf("SaveLifecycle() warnings = %q, want one about a rule not kept", warnings)
	}
	if f.calls != 5 {
		t.Errorf("SaveLifecycle() made %d requests, want 5", f.calls)
	}
}

func TestSaveLifecycleReadsBackOnceWithoutDelays(t *testing.T) {
	f := &fakeS3{script: []http.HandlerFunc{noLifecycle, ok, noLifecycle}}
	saved, err := SaveLifecycle(t.Context(), newFakeClientOf(t, f, minio.ID), s3kind.Default{}, "b", lifecycleRevision(nil), tmpRule)
	if err != nil {
		t.Fatalf("SaveLifecycle(): %v", err)
	}
	warnings := saved.Warnings
	if len(warnings) != 1 {
		t.Errorf("SaveLifecycle() warnings = %q, want one", warnings)
	}
	if f.calls != 3 {
		t.Errorf("SaveLifecycle() made %d requests, want 3", f.calls)
	}
}
