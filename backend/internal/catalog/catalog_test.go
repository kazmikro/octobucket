package catalog

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func open(t *testing.T) *Catalog {
	t.Helper()
	c, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func put(t *testing.T, c *Catalog, conn, bucket string, entries ...Entry) {
	t.Helper()
	if err := c.Put(t.Context(), conn, bucket, entries); err != nil {
		t.Fatalf("Put(%s, %s): %v", conn, bucket, err)
	}
}

func entry(key, mode string) Entry {
	return Entry{Ref: Ref{Key: key}, ETag: "e-" + key, Mode: mode}
}

func TestOpenCreatesTheConfigDirectoryOfAFirstRun(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not", "there", "yet")
	c, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("Open in a missing directory: %v", err)
	}
	defer c.Close()
	put(t, c, "c", "b", entry("a", "sseC"))
}

func TestEntryFresh(t *testing.T) {
	at := time.Date(2026, 11, 19, 10, 0, 0, 123e6, time.UTC)
	tests := []struct {
		name         string
		give         Entry
		giveETag     string
		giveModified time.Time
		want         bool
	}{
		{name: "same content", give: Entry{ETag: "a", Modified: at}, giveETag: "a", giveModified: at, want: true},
		{name: "other ETag", give: Entry{ETag: "a", Modified: at}, giveETag: "b", giveModified: at},
		{
			name: "rewritten with the same ETag", give: Entry{ETag: "a", Modified: at},
			giveETag: "a", giveModified: at.Add(time.Second),
		},
		{name: "stored without a time", give: Entry{ETag: "a"}, giveETag: "a", giveModified: at, want: true},
		{name: "stored without a time, other ETag", give: Entry{ETag: "a"}, giveETag: "b", giveModified: at},
		{
			name: "a version never changes", give: Entry{Ref: Ref{VersionID: "v1"}, ETag: "a"},
			giveETag: "b", giveModified: at, want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.give.Fresh(tt.giveETag, tt.giveModified); got != tt.want {
				t.Errorf("Fresh(%q, %v) = %v, want %v", tt.giveETag, tt.giveModified, got, tt.want)
			}
		})
	}
}

func TestPutGetRoundTripAndReopen(t *testing.T) {
	dir := t.TempDir()
	c, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	want := Entry{
		Ref: Ref{Key: "a/b.txt", VersionID: "v7"}, ETag: "etag",
		Modified: time.Date(2026, 11, 19, 10, 0, 0, 123e6, time.UTC),
		Mode:     "sseC", KeyID: "k1", KMSKeyID: "arn", TriedKeyID: "k0",
	}
	put(t, c, "c1", "b1", want)
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	c, err = Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("Open again: %v", err)
	}
	defer c.Close()
	got, err := c.Get(t.Context(), "c1", "b1", []Ref{want.Ref, {Key: "missing"}})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if diff := cmp.Diff(map[Ref]Entry{want.Ref: want}, got); diff != "" {
		t.Errorf("Get(c1, b1) mismatch (-want +got):\n%s", diff)
	}
	other, _ := c.Get(t.Context(), "c2", "b1", []Ref{want.Ref})
	if len(other) != 0 {
		t.Errorf("Get(c2, b1) = %+v, want empty: an entry leaked into another connection", other)
	}
}

func TestRangeSummaryFindUnderPrefix(t *testing.T) {
	c := open(t)
	put(t, c, "c", "b",
		entry("a/1", "sseC"), entry("a/2", "notDetected"), entry("a/3", "notDetected"),
		entry("a0", "sseS3"), // sorts right after the prefix "a/"
		entry("b/1", "sseC"),
		Entry{Ref: Ref{Key: "a/1", VersionID: "old"}, Mode: "notDetected"},
	)

	got, err := c.Range(t.Context(), "c", "b", "a/1", "a/2")
	if err != nil {
		t.Fatalf("Range: %v", err)
	}
	if len(got) != 3 { // a/1, its old version, a/2
		t.Errorf("Range(a/1, a/2) = %d entries %+v, want 3", len(got), got)
	}

	sum, err := c.Summary(t.Context(), "c", "b", "a/")
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	want := map[string]int{"sseC": 1, "notDetected": 2}
	if diff := cmp.Diff(want, sum); diff != "" {
		t.Errorf("Summary(a/) mismatch, current objects only (-want +got):\n%s", diff)
	}
	all, _ := c.Summary(t.Context(), "c", "b", "")
	if all["sseC"] != 2 || all["sseS3"] != 1 {
		t.Errorf("Summary() of the bucket = %v, want sseC 2 and sseS3 1", all)
	}

	page, err := c.Find(t.Context(), "c", "b", "a/", "notDetected", "", 1)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(page) != 1 || page[0].Key != "a/2" {
		t.Fatalf("Find(a/, notDetected) first page = %+v, want a/2", page)
	}
	page, _ = c.Find(t.Context(), "c", "b", "a/", "notDetected", page[0].Key, 10)
	if len(page) != 1 || page[0].Key != "a/3" {
		t.Errorf("Find(a/, notDetected) after a/2 = %+v, want a/3", page)
	}
}

func TestPruneForgetsObjectsAListingNoLongerShows(t *testing.T) {
	c := open(t)
	put(t, c, "c", "b", entry("a/1", "sseC"), entry("a/2", "sseC"), entry("a/3", "sseC"),
		entry("a/4", "sseC"), entry("a/9", "sseC"), entry("z", "sseC"))
	keys := func() []string {
		t.Helper()
		var out []string
		for after := ""; ; {
			page, err := c.Find(t.Context(), "c", "b", "", "sseC", after, 2)
			if err != nil {
				t.Fatalf("Find: %v", err)
			}
			if len(page) == 0 {
				return out
			}
			for _, e := range page {
				out = append(out, e.Key)
			}
			after = page[len(page)-1].Key
		}
	}

	// A listing page showed a/1 and a/3: a/2 between them is gone.
	err := c.Prune(t.Context(), "c", "b", "a/", "", "a/3", map[string]bool{"a/1": true, "a/3": true})
	if err != nil {
		t.Fatalf("Prune of the first page: %v", err)
	}
	if diff := cmp.Diff([]string{"a/1", "a/3", "a/4", "a/9", "z"}, keys()); diff != "" {
		t.Fatalf("keys after the first page mismatch (-want +got):\n%s", diff)
	}
	// The last page ended at a/4: the rest of the prefix is gone, z is outside.
	err = c.Prune(t.Context(), "c", "b", "a/", "a/3", "", map[string]bool{"a/4": true})
	if err != nil {
		t.Fatalf("Prune of the last page: %v", err)
	}
	if diff := cmp.Diff([]string{"a/1", "a/3", "a/4", "z"}, keys()); diff != "" {
		t.Errorf("keys after the last page mismatch (-want +got):\n%s", diff)
	}
}

// counts sums the objects of every key over its places.
func counts(t *testing.T, c *Catalog) map[string]int {
	t.Helper()
	places, err := c.KeyPlaces(t.Context())
	if err != nil {
		t.Fatalf("KeyPlaces: %v", err)
	}
	out := make(map[string]int)
	for keyID, list := range places {
		for _, p := range list {
			out[keyID] += p.Objects
		}
	}
	return out
}

func TestKeyPlacesCountObjectsPerKey(t *testing.T) {
	c := open(t)
	ctx := t.Context()
	for _, w := range []struct {
		bucket string
		r      Ref
	}{
		{"b", Ref{Key: "both"}}, {"b", Ref{Key: "both", VersionID: "v1"}},
		{"b", Ref{Key: "remembered", VersionID: "v2"}}, {"b2", Ref{Key: "both"}},
	} {
		if err := c.RememberKey(ctx, "c", w.bucket, w.r, "k1"); err != nil {
			t.Fatalf("RememberKey: %v", err)
		}
	}
	if err := c.RememberKey(ctx, "c", "b", Ref{Key: "forgotten"}, ""); err != nil {
		t.Fatalf("RememberKey: %v", err)
	}
	put(t, c, "c", "b",
		Entry{Ref: Ref{Key: "both"}, Mode: "sseC", KeyID: "k1"},
		Entry{Ref: Ref{Key: "uploaded"}, Mode: "sseC", KeyID: "k1"},
		Entry{Ref: Ref{Key: "tried"}, Mode: "sseCKeyMismatch", TriedKeyID: "k1"},
		Entry{Ref: Ref{Key: "other"}, Mode: "sseC", KeyID: "k2"},
		entry("plain", "notDetected"),
	)
	got, err := c.KeyPlaces(ctx)
	if err != nil {
		t.Fatalf("KeyPlaces: %v", err)
	}
	// k1: b/both (current and v1, both tables), b/remembered, b/uploaded; b2/both.
	want := map[string][]Place{
		"k1": {{Conn: "c", Bucket: "b", Objects: 3}, {Conn: "c", Bucket: "b2", Objects: 1}},
		"k2": {{Conn: "c", Bucket: "b", Objects: 1}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("KeyPlaces() mismatch (-want +got):\n%s", diff)
	}
}

// A deleted connection leaves, per key, how many of its objects were known
// and where; only deleting the key forgets that.
func TestKeyPlacesOutliveTheConnection(t *testing.T) {
	c := open(t)
	ctx := t.Context()
	put(t, c, "old", "b",
		Entry{Ref: Ref{Key: "a"}, Mode: "sseC", KeyID: "k1"},
		Entry{Ref: Ref{Key: "b"}, Mode: "sseC", KeyID: "k1"},
		Entry{Ref: Ref{Key: "c"}, Mode: "sseC", KeyID: "k2"},
		entry("plain", "notDetected"),
	)
	if err := c.RememberKey(ctx, "old", "b2", Ref{Key: "x", VersionID: "v1"}, "k1"); err != nil {
		t.Fatalf("RememberKey: %v", err)
	}
	put(t, c, "new", "b", Entry{Ref: Ref{Key: "a"}, Mode: "sseC", KeyID: "k1"})
	gone := RemovedConn{Name: "Archive", Where: "s3.example.com"}
	if err := c.ForgetConnection(ctx, "old", gone); err != nil {
		t.Fatalf("ForgetConnection: %v", err)
	}
	if sum, _ := c.Summary(ctx, "old", "b", ""); len(sum) != 0 {
		t.Errorf("Summary() after ForgetConnection = %v, want empty", sum)
	}
	removed := func(bucket string, n int) Place {
		return Place{Conn: "old", Bucket: bucket, Objects: n, Removed: true, ConnName: gone.Name,
			Where: gone.Where}
	}
	want := map[string][]Place{
		"k1": {{Conn: "new", Bucket: "b", Objects: 1}, removed("b", 2), removed("b2", 1)},
		"k2": {removed("b", 1)},
	}
	got, err := c.KeyPlaces(ctx)
	if err != nil {
		t.Fatalf("KeyPlaces: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("KeyPlaces() after ForgetConnection mismatch (-want +got):\n%s", diff)
	}
	if err := c.ForgetKey(ctx, "k1", "sseCNoKey"); err != nil {
		t.Fatalf("ForgetKey: %v", err)
	}
	if diff := cmp.Diff(map[string]int{"k2": 1}, counts(t, c)); diff != "" {
		t.Errorf("objects after ForgetKey(k1) mismatch (-want +got):\n%s", diff)
	}
}

// A catalog of schema 1 keeps its records when it opens with schema 2.
func TestOpenMigratesSchema1(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "catalog.db"))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	for _, q := range []string{
		schemaV1,
		`INSERT INTO encryption VALUES ('c', 'b', 'read', '', 'e', 0, 'sseC', 'k1', '', '')`,
		`INSERT INTO encryption VALUES ('c', 'b', 'plain', '', 'e', 0, 'notDetected', '', '', '')`,
		`INSERT INTO object_keys VALUES ('c', 'b2', 'doc', 'v1', 'k1')`,
		"PRAGMA user_version = 1",
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	c, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("Open(schema 1): %v", err)
	}
	defer c.Close()
	var v int
	if err := c.db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&v); err != nil || v != schemaVersion {
		t.Fatalf("user_version = %d (%v), want %d", v, err, schemaVersion)
	}
	got, err := c.Get(t.Context(), "c", "b", []Ref{{Key: "read"}, {Key: "plain"}})
	if err != nil || got[Ref{Key: "read"}].KeyID != "k1" || got[Ref{Key: "plain"}].Mode != "notDetected" {
		t.Errorf("Get() after the migration = %+v, %v; want both records", got, err)
	}
	if k, _ := c.KeyFor(t.Context(), "c", "b2", Ref{Key: "doc", VersionID: "v1"}); k != "k1" {
		t.Errorf("KeyFor() after the migration = %q, want k1", k)
	}
	if diff := cmp.Diff(map[string]int{"k1": 2}, counts(t, c)); diff != "" {
		t.Errorf("objects after the migration mismatch (-want +got):\n%s", diff)
	}
	// The places of the records are marked: they stay when the records go.
	put(t, c, "c", "b", entry("read", "notDetected"))
	if err := c.RecordWrite(t.Context(), "c", "b2", Entry{Ref: Ref{Key: "doc", VersionID: "v1"}}); err != nil {
		t.Fatalf("RecordWrite: %v", err)
	}
	got2, err := c.KeyPlaces(t.Context())
	if err != nil {
		t.Fatalf("KeyPlaces: %v", err)
	}
	want := map[string][]Place{"k1": {{Conn: "c", Bucket: "b"}, {Conn: "c", Bucket: "b2"}}}
	if diff := cmp.Diff(want, got2); diff != "" {
		t.Errorf("KeyPlaces() of migrated records mismatch (-want +got):\n%s", diff)
	}
}

// A place of a key outlives the records that put it there: an unkeyed write
// over the object, a listing that no longer shows it, a scan that finds it
// plain. Older versions may still need the key; only ForgetKey drops it.
func TestKeyPlacesOutliveTheirRecords(t *testing.T) {
	c := open(t)
	ctx := t.Context()
	keyed := Entry{Ref: Ref{Key: "doc"}, ETag: "e", Mode: "sseC", KeyID: "k1"}
	if err := c.RecordWrite(ctx, "c", "written", keyed); err != nil {
		t.Fatalf("RecordWrite: %v", err)
	}
	if err := c.RememberKey(ctx, "c", "remembered", Ref{Key: "doc", VersionID: "v1"}, "k1"); err != nil {
		t.Fatalf("RememberKey: %v", err)
	}
	put(t, c, "c", "scanned", keyed)
	if err := c.RecordWrite(ctx, "c", "written", Entry{Ref: Ref{Key: "doc", VersionID: "v2"}}); err != nil {
		t.Fatalf("RecordWrite(unkeyed): %v", err)
	}
	if err := c.RememberKey(ctx, "c", "remembered", Ref{Key: "doc", VersionID: "v1"}, ""); err != nil {
		t.Fatalf("RememberKey(none): %v", err)
	}
	if err := c.Prune(ctx, "c", "scanned", "", "", "", nil); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	got, err := c.KeyPlaces(ctx)
	if err != nil {
		t.Fatalf("KeyPlaces: %v", err)
	}
	want := map[string][]Place{"k1": {
		{Conn: "c", Bucket: "remembered"}, {Conn: "c", Bucket: "scanned"}, {Conn: "c", Bucket: "written"},
	}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("KeyPlaces() without records mismatch (-want +got):\n%s", diff)
	}
	if err := c.ForgetConnection(ctx, "c", RemovedConn{Name: "gone"}); err != nil {
		t.Fatalf("ForgetConnection: %v", err)
	}
	got, _ = c.KeyPlaces(ctx)
	if len(got["k1"]) != 3 || !got["k1"][0].Removed || got["k1"][0].ConnName != "gone" {
		t.Errorf("KeyPlaces() after ForgetConnection = %+v, want the 3 places removed", got)
	}
	if err := c.ForgetKey(ctx, "k1", "sseCNoKey"); err != nil {
		t.Fatalf("ForgetKey: %v", err)
	}
	if got, _ := c.KeyPlaces(ctx); len(got) != 0 {
		t.Errorf("KeyPlaces() after ForgetKey = %+v, want none", got)
	}
}

func TestRememberedKeysAndForgetting(t *testing.T) {
	c := open(t)
	ctx := t.Context()
	version := Ref{Key: "doc", VersionID: "v1"}
	if err := c.RememberKey(ctx, "c", "b", version, "k1"); err != nil {
		t.Fatalf("RememberKey: %v", err)
	}
	got, err := c.KeyFor(ctx, "c", "b", version)
	if err != nil {
		t.Fatalf("KeyFor: %v", err)
	}
	if got != "k1" {
		t.Fatalf("KeyFor(doc v1) = %q, want %q", got, "k1")
	}
	if got, _ := c.KeyFor(ctx, "c", "b", Ref{Key: "doc"}); got != "" {
		t.Errorf("KeyFor(current doc) = %q, want none: the key belongs to an old version", got)
	}
	put(t, c, "c", "b",
		Entry{Ref: Ref{Key: "read"}, Mode: "sseC", KeyID: "k1"},
		Entry{Ref: Ref{Key: "tried"}, Mode: "sseCKeyMismatch", TriedKeyID: "k1"},
		Entry{Ref: Ref{Key: "other"}, Mode: "sseC", KeyID: "k2"},
	)

	if err := c.ForgetKey(ctx, "k1", "sseCNoKey"); err != nil {
		t.Fatalf("ForgetKey: %v", err)
	}
	if got, _ := c.KeyFor(ctx, "c", "b", version); got != "" {
		t.Errorf("KeyFor(doc v1) after ForgetKey = %q, want none", got)
	}
	// What was read with the key or failed with it still needs a key.
	sum, _ := c.Summary(ctx, "c", "b", "")
	if diff := cmp.Diff(map[string]int{"sseC": 1, "sseCNoKey": 2}, sum); diff != "" {
		t.Errorf("Summary() after ForgetKey mismatch (-want +got):\n%s", diff)
	}
	got2, _ := c.Get(ctx, "c", "b", []Ref{{Key: "read"}, {Key: "tried"}})
	for r, e := range got2 {
		if e.KeyID != "" || e.TriedKeyID != "" {
			t.Errorf("entry %s after ForgetKey still names a key: %+v", r.Key, e)
		}
	}
	if n := counts(t, c); n["k1"] != 0 {
		t.Errorf("objects of k1 after ForgetKey = %d, want 0", n["k1"])
	}

	if err := c.ForgetConnection(ctx, "c", RemovedConn{}); err != nil {
		t.Fatalf("ForgetConnection: %v", err)
	}
	if sum, _ := c.Summary(ctx, "c", "b", ""); len(sum) != 0 {
		t.Errorf("Summary() after ForgetConnection = %v, want empty", sum)
	}
}
