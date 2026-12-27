package s3x

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/provider/hetzner"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// A key DeleteObjects refuses is a failure of its own, its code kept and
// classified: a refused permission is accessDenied, any other code internal.
func TestDeleteClassifiesRefusedKeys(t *testing.T) {
	c := newServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<DeleteResult>`+
			`<Error><Key>denied</Key><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`+
			`<Error><Key>odd</Key><Code>InternalError</Code><Message>oops</Message></Error>`+
			`</DeleteResult>`)
	}))
	q := s3kind.QuirksOf(testRegistry(t), hetzner.ID)
	res, err := Delete(t.Context(), c, q, "b", []string{"denied", "odd", "ok"}, nil, nil)
	if err != nil {
		t.Fatalf("Delete(): %v", err)
	}
	want := DeleteResult{Deleted: 1, Failed: 2, Errors: []DeleteFailure{
		{Key: "denied", Code: "AccessDenied", Message: "Access Denied", Kind: rpc.KindAccessDenied},
		{Key: "odd", Code: "InternalError", Message: "oops", Kind: rpc.KindInternal},
	}}
	if diff := cmp.Diff(want, res); diff != "" {
		t.Errorf("Delete() mismatch (-want +got):\n%s", diff)
	}
}

var deleteKeyPattern = regexp.MustCompile(`<Key>([^<]*)</Key>`)

// refuseAll answers a DeleteObjects by refusing every key it names.
func refuseAll(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var b strings.Builder
	b.WriteString(`<DeleteResult>`)
	for _, m := range deleteKeyPattern.FindAllStringSubmatch(string(body), -1) {
		fmt.Fprintf(&b, `<Error><Key>%s</Key><Code>AccessDenied</Code><Message>no</Message></Error>`, m[1])
	}
	b.WriteString(`</DeleteResult>`)
	fmt.Fprint(w, b.String())
}

// Every refused key is counted, while only the first ones are listed.
func TestDeleteCountsEveryFailure(t *testing.T) {
	c := newServerClient(t, http.HandlerFunc(refuseAll))
	q := s3kind.QuirksOf(testRegistry(t), hetzner.ID)
	keys := make([]string, 0, 250)
	for i := range 250 {
		keys = append(keys, fmt.Sprintf("k%03d", i))
	}
	res, err := Delete(t.Context(), c, q, "b", keys, nil, nil)
	if err != nil {
		t.Fatalf("Delete(): %v", err)
	}
	if res.Deleted != 0 || res.Failed != 250 || len(res.Errors) != source.MaxDeleteErrors ||
		!res.ErrorsTruncated {
		t.Errorf("Delete() = {deleted %d, failed %d, %d errors, truncated %v}, "+
			"want {0, 250, %d, true}", res.Deleted, res.Failed, len(res.Errors),
			res.ErrorsTruncated, source.MaxDeleteErrors)
	}
}

// A listing that fails after a page of a folder was deleted returns what was
// deleted together with the error.
func TestDeleteFailingMidwayKeepsWhatWasDone(t *testing.T) {
	listed := 0
	c := newServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Query().Has("delete"):
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "<Key>d/b</Key>") {
				fmt.Fprint(w, `<DeleteResult><Error><Key>d/b</Key><Code>AccessDenied</Code>`+
					`<Message>no</Message></Error></DeleteResult>`)
				return
			}
			fmt.Fprint(w, `<DeleteResult></DeleteResult>`)
		case listed == 0:
			listed++
			fmt.Fprint(w, `<ListBucketResult><IsTruncated>true</IsTruncated>`+
				`<NextContinuationToken>t</NextContinuationToken>`+
				`<Contents><Key>d/a</Key></Contents><Contents><Key>d/b</Key></Contents>`+
				`</ListBucketResult>`)
		default:
			apiError(http.StatusForbidden, "AccessDenied", "no listing")(w, r)
		}
	}))
	q := s3kind.QuirksOf(testRegistry(t), hetzner.ID)
	res, err := Delete(t.Context(), c, q, "b", []string{"k"}, []string{"d/"}, nil)
	if rpc.AsError(err).Kind() != rpc.KindAccessDenied {
		t.Fatalf("Delete() error = %v, want accessDenied", err)
	}
	if res.Deleted != 2 || res.Failed != 1 || len(res.Errors) != 1 || res.Errors[0].Key != "d/b" {
		t.Errorf("Delete() = %+v, want 2 deleted (k, d/a) and d/b failed", res)
	}
}
