// Package catalog remembers what is known about objects between runs: the
// encryption a check found, and the key a user picked for an object or
// version. It lives in <config>/catalog.db (SQLite).
package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	_ "modernc.org/sqlite" // the "sqlite" database/sql driver
)

// Ref addresses an object in a bucket; VersionID "" is the current version.
type Ref struct {
	Key       string
	VersionID string
}

// Entry is the encryption found for an object.
type Entry struct {
	Ref

	// ETag and Modified identify the content the entry describes; see Fresh.
	ETag     string
	Modified time.Time
	Mode     string
	// KeyID is the saved key the object was read with.
	KeyID    string
	KMSKeyID string
	// TriedKeyID is the saved key that was tried without success ("" when
	// there was none to try). Such an entry is outdated once another key
	// would be tried.
	TriedKeyID string
}

// Fresh reports whether the entry still describes the object a listing
// shows with this ETag and modification time. A version never changes. An
// entry stored without a time (by an upload or a HEAD, which do not learn
// the listing's time) is matched by ETag alone.
func (e Entry) Fresh(etag string, modified time.Time) bool {
	if e.VersionID != "" {
		return true
	}
	if e.ETag != etag {
		return false
	}
	return e.Modified.IsZero() || e.Modified.UnixMilli() == modified.UnixMilli()
}

// Catalog is safe for concurrent use.
type Catalog struct {
	db *sql.DB
}

const schemaVersion = 2

const schemaV1 = `
CREATE TABLE encryption (
	conn         TEXT NOT NULL,
	bucket       TEXT NOT NULL,
	key          TEXT NOT NULL,
	version      TEXT NOT NULL,
	etag         TEXT NOT NULL,
	modified_ms  INTEGER NOT NULL,
	mode         TEXT NOT NULL,
	key_id       TEXT NOT NULL,
	kms_key_id   TEXT NOT NULL,
	tried_key_id TEXT NOT NULL,
	PRIMARY KEY (conn, bucket, key, version)
) WITHOUT ROWID;

CREATE TABLE object_keys (
	conn    TEXT NOT NULL,
	bucket  TEXT NOT NULL,
	key     TEXT NOT NULL,
	version TEXT NOT NULL,
	key_id  TEXT NOT NULL,
	PRIMARY KEY (conn, bucket, key, version)
) WITHOUT ROWID;
`

// keyedObjects lists every object known to need a saved key, once per key
// (its versions count once): remembered for it, or read or written with it.
const keyedObjects = `
	SELECT conn, bucket, key, key_id FROM object_keys WHERE key_id != ''
	UNION
	SELECT conn, bucket, key, key_id FROM encryption WHERE key_id != ''`

// schemaV2 keeps, per key, the buckets where objects were encrypted with
// it, past the records of those objects: a record goes when the current
// object is replaced or gone, while older versions may still need the key.
// A removed connection leaves its name, a hint of where it pointed and the
// number of its objects then.
const schemaV2 = `
CREATE TABLE key_places (
	key_id     TEXT NOT NULL,
	conn       TEXT NOT NULL,
	bucket     TEXT NOT NULL,
	removed    INTEGER NOT NULL DEFAULT 0,
	conn_name  TEXT NOT NULL DEFAULT '',
	conn_where TEXT NOT NULL DEFAULT '',
	objects    INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (key_id, conn, bucket)
) WITHOUT ROWID;

INSERT INTO key_places (key_id, conn, bucket)
SELECT DISTINCT key_id, conn, bucket FROM (` + keyedObjects + `);
`

const markPlace = `INSERT OR IGNORE INTO key_places (key_id, conn, bucket) VALUES (?, ?, ?)`

// Open opens (and creates) <dir>/catalog.db. On a first run dir does not
// exist yet: unlike the JSON files next to it, the database is created at
// once, not on the first save.
func Open(ctx context.Context, dir string) (*Catalog, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	dsn := "file:" + filepath.Join(dir, "catalog.db") + "?" + q.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	c := &Catalog{db: db}
	if err := c.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("catalog.db: %w", err)
	}
	return c, nil
}

func (c *Catalog) migrate(ctx context.Context) error {
	var v int
	if err := c.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	switch {
	case v == schemaVersion:
		return nil
	case v > schemaVersion:
		return fmt.Errorf("written by a newer version (schema %d)", v)
	}
	return c.tx(ctx, func(tx *sql.Tx) error {
		// steps[v] brings a database of schema v to v+1.
		steps := []string{schemaV1, schemaV2}
		for _, step := range steps[v:] {
			if _, err := tx.ExecContext(ctx, step); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion))
		return err
	})
}

func (c *Catalog) Close() error { return c.db.Close() }

func (c *Catalog) tx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// Put stores entries, replacing what was known about the same objects.
func (c *Catalog) Put(ctx context.Context, conn, bucket string, entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	return c.tx(ctx, func(tx *sql.Tx) error {
		st, err := tx.PrepareContext(ctx, `
			INSERT OR REPLACE INTO encryption
				(conn, bucket, key, version, etag, modified_ms, mode, key_id, kms_key_id, tried_key_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer st.Close()
		marked := make(map[string]bool)
		for _, e := range entries {
			_, err := st.ExecContext(ctx, conn, bucket, e.Key, e.VersionID, e.ETag,
				millis(e.Modified), e.Mode, e.KeyID, e.KMSKeyID, e.TriedKeyID)
			if err != nil {
				return err
			}
			if e.KeyID == "" || marked[e.KeyID] {
				continue
			}
			if _, err := tx.ExecContext(ctx, markPlace, e.KeyID, conn, bucket); err != nil {
				return err
			}
			marked[e.KeyID] = true
		}
		return nil
	})
}

const entryColumns = "key, version, etag, modified_ms, mode, key_id, kms_key_id, tried_key_id"

func (c *Catalog) Get(ctx context.Context, conn, bucket string, refs []Ref) (map[Ref]Entry, error) {
	out := make(map[Ref]Entry, len(refs))
	err := c.tx(ctx, func(tx *sql.Tx) error {
		st, err := tx.PrepareContext(ctx, "SELECT "+entryColumns+` FROM encryption
			WHERE conn = ? AND bucket = ? AND key = ? AND version = ?`)
		if err != nil {
			return err
		}
		defer st.Close()
		for _, r := range refs {
			e, err := scanEntry(st.QueryRowContext(ctx, conn, bucket, r.Key, r.VersionID))
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			out[r] = e
		}
		return nil
	})
	return out, err
}

// Range returns the entries of all keys from first to last, both included:
// what is known about one page of a listing, in one query.
func (c *Catalog) Range(
	ctx context.Context, conn, bucket, first, last string,
) (map[Ref]Entry, error) {
	rows, err := c.db.QueryContext(ctx, "SELECT "+entryColumns+` FROM encryption
		WHERE conn = ? AND bucket = ? AND key >= ? AND key <= ?`, conn, bucket, first, last)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[Ref]Entry)
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out[e.Ref] = e
	}
	return out, rows.Err()
}

// Summary counts the current objects under prefix by mode.
func (c *Catalog) Summary(ctx context.Context, conn, bucket, prefix string) (map[string]int, error) {
	q, args := underPrefix(`SELECT mode, COUNT(*) FROM encryption
		WHERE conn = ? AND bucket = ? AND version = ''`, conn, bucket, prefix)
	rows, err := c.db.QueryContext(ctx, q+" GROUP BY mode", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var (
			mode string
			n    int
		)
		if err := rows.Scan(&mode, &n); err != nil {
			return nil, err
		}
		out[mode] = n
	}
	return out, rows.Err()
}

// Find lists up to limit current objects under prefix with the given mode,
// in key order, starting after the key `after`.
func (c *Catalog) Find(
	ctx context.Context, conn, bucket, prefix, mode, after string, limit int,
) ([]Entry, error) {
	q, args := underPrefix("SELECT "+entryColumns+` FROM encryption
		WHERE conn = ? AND bucket = ? AND version = ''`, conn, bucket, prefix)
	q += " AND mode = ? AND key > ? ORDER BY key LIMIT ?"
	rows, err := c.db.QueryContext(ctx, q, append(args, mode, after, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Prune forgets the current objects under prefix with after < key <= last
// that are not in keep: a full listing of that stretch did not show them
// any more. An empty last means "to the end of the prefix".
func (c *Catalog) Prune(
	ctx context.Context, conn, bucket, prefix, after, last string, keep map[string]bool,
) error {
	return c.tx(ctx, func(tx *sql.Tx) error {
		q, args := underPrefix(`SELECT key FROM encryption
			WHERE conn = ? AND bucket = ? AND version = ''`, conn, bucket, prefix)
		q += " AND key > ?"
		args = append(args, after)
		if last != "" {
			q += " AND key <= ?"
			args = append(args, last)
		}
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		var gone []string
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				rows.Close()
				return err
			}
			if !keep[key] {
				gone = append(gone, key)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, key := range gone {
			_, err := tx.ExecContext(ctx, `DELETE FROM encryption
				WHERE conn = ? AND bucket = ? AND key = ? AND version = ''`, conn, bucket, key)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// RecordWrite replaces the previous read key for the current object and for
// the precise version reported by the write. An unkeyed write invalidates
// old encryption observations: server-side encryption may still be in use.
func (c *Catalog) RecordWrite(ctx context.Context, conn, bucket string, e Entry) error {
	return c.tx(ctx, func(tx *sql.Tx) error {
		if e.KeyID != "" {
			if _, err := tx.ExecContext(ctx, markPlace, e.KeyID, conn, bucket); err != nil {
				return err
			}
		}
		versions := []string{""}
		if e.VersionID != "" {
			versions = append(versions, e.VersionID)
		}
		for _, version := range versions {
			if e.KeyID == "" {
				for _, table := range []string{"object_keys", "encryption"} {
					_, err := tx.ExecContext(ctx, "DELETE FROM "+table+
						" WHERE conn = ? AND bucket = ? AND key = ? AND version = ?",
						conn, bucket, e.Key, version)
					if err != nil {
						return err
					}
				}
				continue
			}
			_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO object_keys
				(conn, bucket, key, version, key_id) VALUES (?, ?, ?, ?, ?)`,
				conn, bucket, e.Key, version, e.KeyID)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO encryption
				(conn,bucket,key,version,etag,modified_ms,mode,key_id,kms_key_id,tried_key_id)
				VALUES (?,?,?,?,?,0,?,?,'','')`, conn, bucket, e.Key, version, e.ETag, e.Mode, e.KeyID)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// RememberKey records the saved key a user chose for an object or version.
func (c *Catalog) RememberKey(ctx context.Context, conn, bucket string, r Ref, keyID string) error {
	return c.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO object_keys
			(conn, bucket, key, version, key_id) VALUES (?, ?, ?, ?, ?)`,
			conn, bucket, r.Key, r.VersionID, keyID)
		if err != nil || keyID == "" {
			return err
		}
		_, err = tx.ExecContext(ctx, markPlace, keyID, conn, bucket)
		return err
	})
}

// KeyFor returns the remembered key of an object or version ("" if none).
func (c *Catalog) KeyFor(ctx context.Context, conn, bucket string, r Ref) (string, error) {
	var keyID string
	err := c.db.QueryRowContext(ctx, `SELECT key_id FROM object_keys
		WHERE conn = ? AND bucket = ? AND key = ? AND version = ?`,
		conn, bucket, r.Key, r.VersionID).Scan(&keyID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return keyID, err
}

// RemovedConn is what is kept of a deleted connection to tell where the
// objects of a key were.
type RemovedConn struct {
	Name string
	// Where is a short hint of the storage (no secret), such as its host.
	Where string
}

// ForgetConnection drops everything known through a deleted connection,
// except where its objects were encrypted with saved keys: those places
// keep the connection's name, where and the number of objects known then.
func (c *Catalog) ForgetConnection(ctx context.Context, conn string, removed RemovedConn) error {
	return c.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE key_places
			SET removed = 1, conn_name = ?, conn_where = ?
			WHERE conn = ? AND removed = 0`, removed.Name, removed.Where, conn)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO key_places
				(key_id, conn, bucket, removed, conn_name, conn_where, objects)
			SELECT key_id, conn, bucket, 1, ?, ?, COUNT(*) FROM (`+keyedObjects+`)
			WHERE conn = ? GROUP BY key_id, bucket
			ON CONFLICT (key_id, conn, bucket) DO UPDATE SET objects = excluded.objects`,
			removed.Name, removed.Where, conn)
		if err != nil {
			return err
		}
		for _, table := range []string{"encryption", "object_keys"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE conn = ?", conn); err != nil {
				return err
			}
		}
		return nil
	})
}

// Place is a bucket where objects were known to be encrypted with a key.
type Place struct {
	Conn   string
	Bucket string
	// Objects is the number of them known now; 0 when none is known any
	// more, though others (older versions, say) may still need the key.
	Objects int
	// Removed is set once the connection was deleted: Objects is the
	// number known then, ConnName and Where are what it was.
	Removed  bool
	ConnName string
	Where    string
}

// KeyPlaces returns, per saved key, the places of the objects known to need
// it, those of deleted connections last. Records outlive objects deleted
// elsewhere until a listing prunes them, so a count can be too high, never
// too low for what the catalog saw; a place stays when its count falls to
// 0, until ForgetKey.
func (c *Catalog) KeyPlaces(ctx context.Context) (map[string][]Place, error) {
	type at struct{ key, conn, bucket string }
	places := make(map[at]*Place)
	var order []at
	add := func(a at, p Place) {
		if have, ok := places[a]; ok {
			have.Objects += p.Objects
			return
		}
		places[a] = &p
		order = append(order, a)
	}
	rows, err := c.db.QueryContext(ctx, `SELECT key_id, conn, bucket, removed, conn_name,
		conn_where, objects FROM key_places`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			a at
			p Place
		)
		if err := rows.Scan(&a.key, &a.conn, &a.bucket, &p.Removed, &p.ConnName, &p.Where,
			&p.Objects); err != nil {
			return nil, err
		}
		p.Conn, p.Bucket = a.conn, a.bucket
		if !p.Removed {
			p.Objects = 0 // counted from the records below
		}
		add(a, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	live, err := c.db.QueryContext(ctx, `SELECT key_id, conn, bucket, COUNT(*) FROM (`+
		keyedObjects+`) GROUP BY key_id, conn, bucket`)
	if err != nil {
		return nil, err
	}
	defer live.Close()
	for live.Next() {
		var (
			a at
			n int
		)
		if err := live.Scan(&a.key, &a.conn, &a.bucket, &n); err != nil {
			return nil, err
		}
		add(a, Place{Conn: a.conn, Bucket: a.bucket, Objects: n})
	}
	if err := live.Err(); err != nil {
		return nil, err
	}
	out := make(map[string][]Place)
	for _, a := range order {
		out[a.key] = append(out[a.key], *places[a])
	}
	for _, list := range out {
		slices.SortFunc(list, func(x, y Place) int {
			if x.Removed != y.Removed {
				if x.Removed {
					return 1
				}
				return -1
			}
			return cmp.Or(cmp.Compare(x.ConnName, y.ConnName), cmp.Compare(x.Conn, y.Conn),
				cmp.Compare(x.Bucket, y.Bucket))
		})
	}
	return out, nil
}

// ForgetKey drops the choices and places of a deleted key. The findings
// made with it become needsKeyMode: the objects still need a customer key,
// now one the application does not have, and that is all that is left to
// tell which objects were lost with it.
func (c *Catalog) ForgetKey(ctx context.Context, keyID, needsKeyMode string) error {
	return c.tx(ctx, func(tx *sql.Tx) error {
		for _, table := range []string{"object_keys", "key_places"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE key_id = ?", keyID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE encryption
			SET mode = ?, key_id = '', tried_key_id = ''
			WHERE key_id = ? OR tried_key_id = ?`, needsKeyMode, keyID, keyID)
		return err
	})
}

// underPrefix adds "key starts with prefix" as a range the primary key serves.
func underPrefix(q, conn, bucket, prefix string) (string, []any) {
	args := []any{conn, bucket}
	if prefix == "" {
		return q, args
	}
	q += " AND key >= ?"
	args = append(args, prefix)
	if end := prefixEnd(prefix); end != "" {
		q += " AND key < ?"
		args = append(args, end)
	}
	return q, args
}

// prefixEnd returns the smallest string greater than every string with the
// prefix ("" if there is none: the prefix is all 0xFF bytes).
func prefixEnd(prefix string) string {
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xFF {
			b[i]++
			return string(b[:i+1])
		}
	}
	return ""
}

type scanner interface {
	Scan(dest ...any) error
}

func scanEntry(s scanner) (Entry, error) {
	var (
		e  Entry
		ms int64
	)
	err := s.Scan(&e.Key, &e.VersionID, &e.ETag, &ms, &e.Mode, &e.KeyID, &e.KMSKeyID, &e.TriedKeyID)
	if ms != 0 {
		e.Modified = time.UnixMilli(ms).UTC()
	}
	return e, err
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}
