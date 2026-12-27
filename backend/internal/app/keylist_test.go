package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

func TestParseKeyList(t *testing.T) {
	tests := []struct {
		name       string
		give       string
		want       []keyTerm
		wantReason string
	}{
		{
			name: "keys and prefixes sorted",
			give: "b.txt\r\n  a/1.txt  \n\ninvoice-*\nphotos/\n",
			want: []keyTerm{{"a/1.txt", false}, {"b.txt", false}, {"invoice-", true}, {"photos/", true}},
		},
		{
			name: "repeats dropped",
			give: "a.txt\na.txt\np*\np*",
			want: []keyTerm{{"a.txt", false}, {"p", true}},
		},
		{
			name: "covered by a prefix",
			give: "photos/a.jpg\nphotos/\nphotos/2024/*\nphoto\nphotos",
			want: []keyTerm{{"photo", false}, {"photos", false}, {"photos/", true}},
		},
		{
			name: "prefix covers the key it equals",
			give: "a\na*",
			want: []keyTerm{{"a", true}},
		},
		{name: "one star only stripped", give: "a**", want: []keyTerm{{"a*", true}}},
		{name: "empty", give: " \n\n", wantReason: source.ProblemKeyListEmpty},
		{name: "bare star", give: "a\n*", wantReason: source.ProblemKeyListBarePrefix},
		{
			name:       "too many",
			give:       strings.Repeat("k\n", maxKeyListLines+1),
			wantReason: source.ProblemKeyListTooMany,
		},
		{name: "at the limit", give: strings.Repeat("k\n", maxKeyListLines), want: []keyTerm{{"k", false}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseKeyList(tt.give)
			c, cerr := checkOf(err)
			if cerr != nil {
				t.Fatalf("parseKeyList: %v", cerr)
			}
			if c.Reason != tt.wantReason {
				t.Fatalf("reason = %q, want %q", c.Reason, tt.wantReason)
			}
			if tt.wantReason != "" {
				if c.Field != "list" {
					t.Errorf("field = %q, want list", c.Field)
				}
				return
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("parseKeyList = %v, want %v", got, tt.want)
			}
		})
	}
}

// memObjects lists sorted keys as S3 does: from the prefix, a page at a time;
// a prefix under gone/ is a missing folder, under lost/ a bucket that is gone.
type memObjects struct {
	source.Objects

	keys []string
}

func (m memObjects) List(_ context.Context, r source.ListRequest) (source.ObjectPage, error) {
	switch {
	case strings.HasPrefix(r.Prefix, "gone/"):
		return source.ObjectPage{}, rpc.Errorf(rpc.KindNotFound, "no folder")
	case strings.HasPrefix(r.Prefix, "lost/"):
		return source.ObjectPage{}, rpc.Errorf(rpc.KindNotFound, "no bucket").WithDetail("bucketNotFound")
	}
	from := 0
	if r.Token != "" {
		from, _ = strconv.Atoi(r.Token)
	}
	var page source.ObjectPage
	for i := from; i < len(m.keys); i++ {
		if !strings.HasPrefix(m.keys[i], r.Prefix) {
			continue
		}
		if r.PageSize > 0 && len(page.Objects) == r.PageSize {
			page.NextToken = strconv.Itoa(i)
			break
		}
		page.Objects = append(page.Objects, source.Object{Key: m.keys[i]})
	}
	return page, nil
}

func keyListApp(t *testing.T) (*App, string) {
	t.Helper()
	a := newConnApp(t)
	c, err := a.conns.Create(t.Context(), conn.Input{Name: "dir", Provider: testdir.ID,
		Settings: json.RawMessage(`{"root":"/tmp"}`)})
	if err != nil {
		t.Fatalf("Create(testdir): %v", err)
	}
	return a, c.ID
}

func TestListByKeys(t *testing.T) {
	a, connID := keyListApp(t)
	objs := memObjects{keys: []string{
		"a/1.txt", "a/1.txt.bak", "a/2.txt", "b/x.log", "b/y.log", "b/z.log", "c/", "c/z", "d.txt",
	}}
	p := listParams{
		bucketRef: bucketRef{ConnID: connID},
		List:      "d.txt\nb/*\nnope.txt\na/1.txt\nzzz*\ngone/\nc/\n",
		PageSize:  2,
	}
	var (
		keys, missing []string
		pages         int
	)
	for {
		got, err := a.listObjects(t.Context(), objs, p)
		if err != nil {
			t.Fatalf("listObjects page %d: %v", pages, err)
		}
		pages++
		if len(got.Objects) > p.PageSize {
			t.Errorf("page %d has %d objects, want at most %d", pages, len(got.Objects), p.PageSize)
		}
		if got.Order != listOrderName || got.Complete != (got.NextToken == "") {
			t.Errorf("page %d: order %q complete %v token %q", pages, got.Order, got.Complete, got.NextToken)
		}
		for _, o := range got.Objects {
			keys = append(keys, o.Key)
		}
		missing = append(missing, got.Missing...)
		if got.Complete {
			break
		}
		p.PageToken = got.NextToken
	}
	wantKeys := []string{"a/1.txt", "b/x.log", "b/y.log", "b/z.log", "c/z", "d.txt"}
	if !slices.Equal(keys, wantKeys) {
		t.Errorf("keys = %v, want %v", keys, wantKeys)
	}
	if want := []string{"gone/*", "nope.txt", "zzz*"}; !slices.Equal(missing, want) {
		t.Errorf("missing = %v, want %v", missing, want)
	}
	if pages < 3 {
		t.Errorf("pages = %d, want the listing split by the page size", pages)
	}
}

func TestListByKeysErrors(t *testing.T) {
	a, connID := keyListApp(t)
	ref := bucketRef{ConnID: connID}
	objs := memObjects{keys: []string{"a"}}

	_, err := a.listObjects(t.Context(), objs, listParams{bucketRef: ref, List: "a\nlost/x"})
	var e *rpc.Error
	if !errors.As(err, &e) || e.Data.Detail != "bucketNotFound" {
		t.Errorf("listObjects(lost bucket) = %v, want the bucket's not-found", err)
	}

	_, err = a.listObjects(t.Context(), objs, listParams{bucketRef: ref, List: "a", PageToken: "zz"})
	if !errors.As(err, &e) || e.Code != rpc.CodeInvalidParams {
		t.Errorf("listObjects(bad token) = %v, want invalid params", err)
	}

	err = listParams{bucketRef: ref, List: "a", Search: "b"}.Validate()
	if !errors.As(err, &e) || e.Code != rpc.CodeInvalidParams {
		t.Errorf("Validate(list and search) = %v, want invalid params", err)
	}
}
