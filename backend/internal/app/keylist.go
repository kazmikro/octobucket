package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// keyTerm is a line of a key list: a key, or with Prefix every key that
// begins with Key.
type keyTerm struct {
	Key    string
	Prefix bool
}

// keyListCursor is where the next page of a key list goes on: the term, and
// the listing token within it (a prefix term spans pages).
type keyListCursor struct {
	Term  int    `json:"t"`
	Token string `json:"k,omitempty"`
}

type checkListParams struct {
	List string `json:"list"`
}

const (
	maxKeyListLines = 1000
	// keyListRequests bounds the work of one page, as object.listDeleted
	// does: a page of many missing keys still answers soon.
	keyListRequests = 100
	// keyListPageSize is the page when the client names none (S3's maximum).
	keyListPageSize = 1000
)

// parseKeyList reads a key list: a key per line from the root, trimmed;
// a line ending in "*" is the prefix before it, one ending in "/" the
// folder's content. The terms come normalized (normalizeTerms).
func parseKeyList(text string) ([]keyTerm, error) {
	var terms []keyTerm
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(terms) == maxKeyListLines {
			return nil, rpc.Problemf("list", source.ProblemKeyListTooMany,
				"the list has more than %d lines", maxKeyListLines).
				WithParams(map[string]any{"max": maxKeyListLines})
		}
		t := keyTerm{Key: line, Prefix: strings.HasSuffix(line, "/")}
		if strings.HasSuffix(line, "*") {
			t = keyTerm{Key: strings.TrimSuffix(line, "*"), Prefix: true}
			if t.Key == "" {
				return nil, rpc.Problemf("list", source.ProblemKeyListBarePrefix,
					"a line of the list is * only")
			}
		}
		terms = append(terms, t)
	}
	if len(terms) == 0 {
		return nil, rpc.Problemf("list", source.ProblemKeyListEmpty, "the list is empty")
	}
	return normalizeTerms(terms), nil
}

// normalizeTerms sorts the terms by key and drops those another covers (a
// repeated term, a key or prefix under a kept prefix). What is left selects
// disjoint key sets, each a contiguous run of the byte order; listed one
// after another they keep the order of object.list ("name") across pages.
func normalizeTerms(terms []keyTerm) []keyTerm {
	slices.SortFunc(terms, func(a, b keyTerm) int {
		if c := strings.Compare(a.Key, b.Key); c != 0 {
			return c
		}
		// A prefix covers the key it equals, so it comes first.
		switch {
		case a.Prefix == b.Prefix:
			return 0
		case a.Prefix:
			return -1
		}
		return 1
	})
	out := make([]keyTerm, 0, len(terms))
	var (
		cover    string
		covering bool
	)
	for _, t := range terms {
		if covering && strings.HasPrefix(t.Key, cover) {
			continue
		}
		if len(out) > 0 && out[len(out)-1] == t {
			continue
		}
		out = append(out, t)
		if t.Prefix {
			cover, covering = t.Key, true
		}
	}
	return out
}

func (a *App) checkList(_ context.Context, p checkListParams) (check, error) {
	_, err := parseKeyList(p.List)
	return checkOf(err)
}

// listByKeys is object.list of a key list: the objects of its terms in key
// order, and the terms that found none (missing: a key as it is, a prefix
// with "*").
func (a *App) listByKeys(ctx context.Context, objs source.Objects, p listParams) (listResult, error) {
	terms, err := parseKeyList(p.List)
	if err != nil {
		return listResult{}, err
	}
	cur, err := decodeKeyListCursor(p.PageToken, len(terms))
	if err != nil {
		return listResult{}, err
	}
	size := p.PageSize
	if size <= 0 {
		size = keyListPageSize
	}
	page := source.ObjectPage{Prefixes: []string{}, Objects: []source.Object{}}
	var missing []string
	for requests := 0; requests < keyListRequests; requests++ {
		if cur.Term == len(terms) || len(page.Objects) >= size {
			break
		}
		t := terms[cur.Term]
		if !t.Prefix {
			o, found, err := findKey(ctx, objs, t.Key)
			if err != nil {
				return listResult{}, err
			}
			if found {
				page.Objects = append(page.Objects, o)
			} else {
				missing = append(missing, t.Key)
			}
			cur = keyListCursor{Term: cur.Term + 1}
			continue
		}
		got, err := objs.List(ctx, source.ListRequest{
			Prefix: t.Key, Recursive: true, Token: cur.Token, PageSize: size - len(page.Objects),
		})
		if termMissing(err) {
			got, err = source.ObjectPage{}, nil
		}
		if err != nil {
			return listResult{}, err
		}
		before := len(page.Objects)
		for _, o := range got.Objects {
			// Folder markers: a download takes files only.
			if !strings.HasSuffix(o.Key, "/") {
				page.Objects = append(page.Objects, o)
			}
		}
		if cur.Token == "" && got.NextToken == "" && len(page.Objects) == before {
			missing = append(missing, t.Key+"*")
		}
		cur = keyListCursor{Term: cur.Term, Token: got.NextToken}
		if got.NextToken == "" {
			cur = keyListCursor{Term: cur.Term + 1}
		}
	}
	if cur.Term < len(terms) {
		page.NextToken = encodeKeyListCursor(cur)
	}
	if err := a.markEncryption(ctx, p.bucketRef, page.Objects); err != nil {
		return listResult{}, err
	}
	return listResult{
		ObjectPage: page, Order: listOrderName, Complete: page.NextToken == "", Missing: missing,
	}, nil
}

// findKey lists from the key itself: in key order the object of that key,
// where there is one, comes first.
func findKey(ctx context.Context, objs source.Objects, key string) (source.Object, bool, error) {
	got, err := objs.List(ctx, source.ListRequest{Prefix: key, Recursive: true, PageSize: 1})
	switch {
	case termMissing(err):
		return source.Object{}, false, nil
	case err != nil:
		return source.Object{}, false, err
	case len(got.Objects) > 0 && got.Objects[0].Key == key:
		return got.Objects[0], true, nil
	}
	return source.Object{}, false, nil
}

// termMissing: the listing of a term found no folder for it (a kind with
// paths). A not-found with a detail is about more than the term (the bucket
// is gone) and stands.
func termMissing(err error) bool {
	var e *rpc.Error
	return errors.As(err, &e) && e.Kind() == rpc.KindNotFound && e.Data.Detail == ""
}

func encodeKeyListCursor(c keyListCursor) string {
	b, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeKeyListCursor(token string, terms int) (keyListCursor, error) {
	var c keyListCursor
	if token == "" {
		return c, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil || c.Term < 0 || c.Term >= terms {
		return keyListCursor{}, rpc.InvalidParamsf("the page token is not one of this list")
	}
	return c, nil
}
