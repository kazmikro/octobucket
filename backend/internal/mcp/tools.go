package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"octobucket/backend/internal/rpc"
)

func tools() []tool {
	return slices.Concat(browseTools(), accessTools(), bucketTools(), operationTools(), jobTools())
}

// The parameters most tools share.
type (
	connRef struct {
		ConnID string `json:"connectionId" jsonschema:"id of the connection, from list_connections"`
	}

	bucketRef struct {
		connRef

		Bucket string `json:"bucket" jsonschema:"bucket name"`
	}

	// placeRef is a bucket, or the connection itself where it has none.
	placeRef struct {
		connRef

		Bucket string `json:"bucket,omitempty" jsonschema:"bucket name; leave out for connections without buckets (FTP, SFTP)"`
	}
)

func (r bucketRef) params() params {
	return params{"connectionId": r.ConnID, "bucket": r.Bucket}
}

func (r placeRef) params() params {
	return params{"connectionId": r.ConnID, "bucket": r.Bucket}
}

// name is the place in the title of a question about the connection conn.
func (r placeRef) name(conn string) string {
	if r.Bucket == "" {
		return "connection " + quoted(conn)
	}
	return "bucket " + quoted(r.Bucket)
}

func (r bucketRef) name(conn string) string { return placeRef(r).name(conn) }

func with(p params, more params) params {
	for k, v := range more {
		p[k] = v
	}
	return p
}

type connection struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Provider string `json:"provider"`
	Summary  string `json:"summary"`
}

func (c *call) connections(ctx context.Context) ([]connection, error) {
	var list struct {
		Items []connection `json:"items"`
	}
	err := c.rpc(ctx, "connection.list", nil, &list)
	return list.Items, err
}

// connName is the name a question shows for a connection: an id tells a
// person nothing.
func (c *call) connName(ctx context.Context, id string) (string, error) {
	list, err := c.connections(ctx)
	if err != nil {
		return "", err
	}
	for _, conn := range list {
		if conn.ID == id {
			return conn.Name, nil
		}
	}
	return "", fmt.Errorf("no connection %s: see list_connections", quoted(id))
}

const (
	defaultPage = 100
	maxPage     = 1000
)

func pageSize(limit int) int {
	if limit <= 0 {
		return defaultPage
	}
	return min(limit, maxPage)
}

type noInput struct{}

type listObjectsInput struct {
	placeRef

	Prefix    string `json:"prefix,omitempty" jsonschema:"folder to list, ending in /; empty for the top"`
	Recursive bool   `json:"recursive,omitempty" jsonschema:"list everything below, without folders"`
	Search    string `json:"search,omitempty" jsonschema:"only keys that continue the prefix with this text, at any depth"`
	PageToken string `json:"pageToken,omitempty" jsonschema:"nextToken of the previous page"`
	Limit     int    `json:"limit,omitempty" jsonschema:"folders and objects per page, 100 by default, at most 1000"`
}

type objectInput struct {
	placeRef

	Key       string `json:"key" jsonschema:"full key or path of the object"`
	VersionID string `json:"versionId,omitempty" jsonschema:"a version instead of the current one"`
}

type prefixInput struct {
	placeRef

	Prefix string `json:"prefix,omitempty" jsonschema:"folder, ending in /; empty for everything"`
}

type pageInput struct {
	bucketRef

	Prefix    string `json:"prefix,omitempty" jsonschema:"folder, ending in /; empty for everything"`
	Key       string `json:"key,omitempty" jsonschema:"only the history of this object"`
	PageToken string `json:"pageToken,omitempty" jsonschema:"nextToken of the previous page"`
	Limit     int    `json:"limit,omitempty" jsonschema:"items per page, 100 by default, at most 1000"`
}

type deletedInput struct {
	bucketRef

	Prefix    string `json:"prefix,omitempty" jsonschema:"folder, ending in /; empty for everything"`
	PageToken string `json:"pageToken,omitempty" jsonschema:"nextToken of the previous page"`
	Limit     int    `json:"limit,omitempty" jsonschema:"items per page, 100 by default, at most 1000"`
}

type folderInput struct {
	placeRef

	Prefix string `json:"prefix,omitempty" jsonschema:"folder to create it in, ending in /; empty for the top"`
	Name   string `json:"name" jsonschema:"name of the new folder, without /"`
}

type restoreInput struct {
	bucketRef

	Keys []string `json:"keys" jsonschema:"keys of deleted objects, from list_deleted"`
}

type deleteInput struct {
	placeRef

	Keys     []string `json:"keys,omitempty" jsonschema:"objects to delete"`
	Prefixes []string `json:"prefixes,omitempty" jsonschema:"folders to delete with everything in them, each ending in /"`
}

type deleteVersionInput struct {
	bucketRef

	Key       string `json:"key" jsonschema:"key of the object"`
	VersionID string `json:"versionId" jsonschema:"version to delete, from list_versions"`
}

type capabilitiesInput struct {
	connRef

	Bucket string `json:"bucket,omitempty" jsonschema:"also check what this bucket supports"`
}

func browseTools() []tool {
	return []tool{
		{
			name: "list_connections", title: "List connections",
			about:  "Lists the storages the user has connected. The id is what other tools take as connectionId.",
			effect: reads, asks: neverAsks, methods: []string{"connection.list"},
			add: run(func(ctx context.Context, c *call, _ noInput) (any, error) {
				list, err := c.connections(ctx)
				return params{"connections": nonNil(list)}, err
			}),
		},
		{
			name: "get_capabilities", title: "Show capabilities",
			about: "Tells what a connection (or a bucket of it) supports: features with their status, " +
				"limits and a reason code when something is missing.",
			effect: reads, asks: neverAsks, methods: []string{"connection.profile"},
			add: run(capabilities),
		},
		{
			name: "list_buckets", title: "List buckets",
			about:  "Lists the buckets of a connection.",
			effect: reads, asks: neverAsks, methods: []string{"bucket.list"},
			add: run(func(ctx context.Context, c *call, in connRef) (any, error) {
				return c.get(ctx, "bucket.list", params{"connectionId": in.ConnID})
			}),
		},
		{
			name: "bucket_info", title: "Show bucket settings",
			about:  "Shows versioning, Object Lock and lifecycle rules of a bucket.",
			effect: reads, asks: neverAsks, methods: []string{"bucket.info", "bucket.getLifecycle"},
			add: run(bucketInfo),
		},
		{
			name: "list_objects", title: "List objects",
			about: "Lists one page of folders and objects. complete=false means there is more: " +
				"pass nextToken as pageToken.",
			effect: reads, asks: neverAsks, methods: []string{"object.list"},
			add: run(listObjects),
		},
		{
			name: "object_info", title: "Show object properties",
			about:  "Shows size, type, metadata, encryption and lock of one object, not its content.",
			effect: reads, asks: neverAsks, methods: []string{"object.head"},
			add: run(func(ctx context.Context, c *call, in objectInput) (any, error) {
				return c.get(ctx, "object.head",
					with(in.params(), params{"key": in.Key, "versionId": in.VersionID}))
			}),
		},
		{
			name: "count_objects", title: "Count objects",
			about:  "Counts the objects of a folder or bucket and their size. Lists everything: slow on large buckets.",
			effect: reads, asks: neverAsks, methods: []string{"object.count"},
			add: run(func(ctx context.Context, c *call, in prefixInput) (any, error) {
				return c.get(ctx, "object.count", with(in.params(), params{"prefix": in.Prefix}))
			}),
		},
		{
			name: "list_versions", title: "List versions",
			about:  "Lists the versions of the objects of a versioned bucket, or of one object.",
			effect: reads, asks: neverAsks, methods: []string{"object.listVersions"},
			add: run(func(ctx context.Context, c *call, in pageInput) (any, error) {
				return c.get(ctx, "object.listVersions", with(in.params(), params{
					"prefix": in.Prefix, "key": in.Key, "recursive": true,
					"pageToken": in.PageToken, "pageSize": pageSize(in.Limit),
				}))
			}),
		},
		{
			name: "list_deleted", title: "List deleted objects",
			about: "Lists deleted objects of a versioned bucket that restore_objects can bring back. " +
				"A page may be short or empty and still have a nextToken.",
			effect: reads, asks: neverAsks, methods: []string{"object.listDeleted"},
			add: run(func(ctx context.Context, c *call, in deletedInput) (any, error) {
				return c.get(ctx, "object.listDeleted", with(in.params(), params{
					"prefix": in.Prefix, "pageToken": in.PageToken, "pageSize": pageSize(in.Limit),
				}))
			}),
		},
		{
			name: "create_folder", title: "Create folder",
			about:  "Creates an empty folder.",
			effect: writes, asks: neverAsks, methods: []string{"object.createFolder"},
			add: run(func(ctx context.Context, c *call, in folderInput) (any, error) {
				return c.get(ctx, "object.createFolder",
					with(in.params(), params{"prefix": in.Prefix, "name": in.Name}))
			}),
		},
		{
			name: "restore_objects", title: "Restore deleted objects",
			about:  "Brings deleted objects of a versioned bucket back by removing their delete markers.",
			effect: writes, asks: neverAsks, methods: []string{"object.restore"},
			add: run(func(ctx context.Context, c *call, in restoreInput) (any, error) {
				return c.get(ctx, "object.restore", with(in.params(), params{"keys": in.Keys}))
			}),
		},
		{
			name: "delete_objects", title: "Delete objects",
			about:  "Deletes objects and whole folders. Asks the user first, showing how much would go.",
			effect: writes, asks: alwaysAsks,
			methods: []string{"connection.list", "object.count", "bucket.info", "object.delete"},
			add:     run(deleteObjects),
		},
		{
			name: "delete_version", title: "Delete a version",
			about:  "Deletes one version of an object for good. Asks the user first.",
			effect: writes, asks: alwaysAsks,
			methods: []string{"connection.list", "object.deleteVersion"},
			add:     run(deleteVersion),
		},
	}
}

func nonNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// listObjects cuts the pages of the backend to the limit: storages with paths
// answer with a whole folder, whatever the page size. The token is the place
// in the backend's page and the token of that page.
func listObjects(ctx context.Context, c *call, in listObjectsInput) (any, error) {
	skip, token := 0, ""
	if in.PageToken != "" {
		n, rest, ok := strings.Cut(in.PageToken, ":")
		var err error
		if skip, err = strconv.Atoi(n); err != nil || !ok || skip < 0 {
			return nil, errors.New("pageToken is not a nextToken of list_objects")
		}
		token = rest
	}
	limit := pageSize(in.Limit)
	page, err := c.get(ctx, "object.list", with(in.params(), params{
		"prefix": in.Prefix, "recursive": in.Recursive, "search": in.Search,
		"pageToken": token, "pageSize": limit,
	}))
	if err != nil {
		return nil, err
	}
	prefixes, _ := page["prefixes"].([]any)
	objects, _ := page["objects"].([]any)
	total := len(prefixes) + len(objects)
	from, to := min(skip, total), min(skip+limit, total)
	page["prefixes"] = nonNil(prefixes[min(from, len(prefixes)):min(to, len(prefixes))])
	page["objects"] = nonNil(objects[max(from-len(prefixes), 0):max(to-len(prefixes), 0)])
	next, _ := page["nextToken"].(string)
	switch {
	case to < total:
		page["nextToken"], page["complete"] = fmt.Sprintf("%d:%s", to, token), false
	case next != "":
		page["nextToken"] = "0:" + next
	}
	return page, nil
}

type feature struct {
	ID     string         `json:"id"`
	Status string         `json:"status"`
	Reason string         `json:"reason,omitempty"`
	Params map[string]any `json:"params,omitempty"`
}

type profile struct {
	Addressing string    `json:"addressing"`
	Features   []feature `json:"features"`
	Warnings   []any     `json:"warnings,omitempty"`
}

func (c *call) profile(ctx context.Context, connID, bucket string) (profile, error) {
	p := params{"connectionId": connID}
	if bucket != "" {
		p["bucket"] = bucket
	}
	var out profile
	err := c.rpc(ctx, "connection.profile", p, &out)
	return out, err
}

func capabilities(ctx context.Context, c *call, in capabilitiesInput) (any, error) {
	return c.profile(ctx, in.ConnID, in.Bucket)
}

func bucketInfo(ctx context.Context, c *call, in bucketRef) (any, error) {
	info, err := c.get(ctx, "bucket.info", in.params())
	if err != nil {
		return nil, err
	}
	lifecycle, err := c.get(ctx, "bucket.getLifecycle", in.params())
	if err != nil {
		info["lifecycleError"] = describe(err).Error()
		return info, nil
	}
	delete(lifecycle, "revision")
	info["lifecycle"] = lifecycle
	return info, nil
}

type count struct {
	Objects      int64  `json:"objects"`
	Bytes        int64  `json:"bytes"`
	DeleteReason string `json:"deleteReason"`
}

func (n count) String() string { return fmt.Sprintf("%d objects, %s", n.Objects, size(n.Bytes)) }

func size(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	f, i := float64(n)/unit, 0
	for f >= unit && i < 4 {
		f /= unit
		i++
	}
	return fmt.Sprintf("%.1f %ciB", f, "KMGTP"[i])
}

func (c *call) count(ctx context.Context, r placeRef, prefix string) (count, error) {
	var n count
	err := c.rpc(ctx, "object.count", with(r.params(), params{"prefix": prefix}), &n)
	return n, err
}

// afterDelete tells the person whether a deletion can be undone.
func (c *call) afterDelete(ctx context.Context, r placeRef) (string, error) {
	const gone = "they cannot be restored"
	if r.Bucket == "" {
		return gone, nil
	}
	var info struct {
		Versioning string   `json:"versioning"`
		Unreadable []string `json:"unreadable"`
	}
	err := c.rpc(ctx, "bucket.info", r.params(), &info)
	switch {
	case hasDetail(err, rpc.KindNotImplemented, ""):
		return "they may not be restorable", nil
	case err != nil:
		return "", err
	case slices.Contains(info.Unreadable, "versioning"):
		return "they may be gone for good: versioning cannot be read", nil
	case info.Versioning == "Enabled":
		return "they can be restored: the bucket keeps versions", nil
	case info.Versioning == "Suspended":
		return "not all can be restored: versioning is suspended", nil
	}
	return gone, nil
}

func deleteObjects(ctx context.Context, c *call, in deleteInput) (any, error) {
	if len(in.Keys)+len(in.Prefixes) == 0 {
		return nil, errors.New("give keys or prefixes to delete")
	}
	if slices.Contains(in.Prefixes, "") {
		return nil, errors.New("an empty prefix is the whole bucket: use delete_bucket, or name the folders")
	}
	// Without the slash it would also take what only begins with the name.
	if i := slices.IndexFunc(in.Prefixes, func(p string) bool { return !strings.HasSuffix(p, "/") }); i >= 0 {
		return nil, fmt.Errorf("the prefix %s does not end in /: folders do, objects go into keys",
			quoted(in.Prefixes[i]))
	}
	conn, err := c.connName(ctx, in.ConnID)
	if err != nil {
		return nil, err
	}
	total, details, err := c.selection(ctx, in.placeRef, in.Keys, in.Prefixes)
	if err != nil {
		return nil, err
	}
	undo, err := c.afterDelete(ctx, in.placeRef)
	if err != nil {
		return nil, err
	}
	if err := c.confirm(question{
		title:    fmt.Sprintf("Delete %s from %s?", total, in.name(conn)),
		warnings: []string{undo}, conn: conn, details: details,
	}); err != nil {
		return nil, err
	}
	return c.get(ctx, "object.delete",
		with(in.params(), params{"keys": in.Keys, "prefixes": in.Prefixes}))
}

// selection sums up chosen objects and folders for a question.
func (c *call) selection(
	ctx context.Context, r placeRef, keys, prefixes []string,
) (total string, details []string, err error) {
	var sum count
	var parts []string
	if len(keys) > 0 {
		parts = append(parts, fmt.Sprintf("%d objects", len(keys)))
		details = quotedList(keys)
	}
	for _, p := range prefixes {
		n, err := c.count(ctx, r, p)
		if err != nil {
			return "", nil, err
		}
		if n.DeleteReason != "" && c.tool.name == "delete_objects" {
			return "", nil, fmt.Errorf("%s cannot be deleted: %s", quoted(p), n.DeleteReason)
		}
		sum.Objects += n.Objects
		sum.Bytes += n.Bytes
		details = append(details, fmt.Sprintf("  everything under %s: %s", quoted(p), n))
	}
	if len(prefixes) > 0 {
		parts = append(parts, fmt.Sprintf("%d folders (%s)", len(prefixes), sum))
	}
	return strings.Join(parts, " and "), details, nil
}

func deleteVersion(ctx context.Context, c *call, in deleteVersionInput) (any, error) {
	conn, err := c.connName(ctx, in.ConnID)
	if err != nil {
		return nil, err
	}
	if err := c.confirm(question{
		title:    fmt.Sprintf("Delete a version from %s?", in.name(conn)),
		warnings: []string{"it cannot be restored"},
		conn:     conn,
		details:  []string{"Object: " + quoted(in.Key), "Version: " + quoted(in.VersionID)},
	}); err != nil {
		return nil, err
	}
	if err := c.rpc(ctx, "object.deleteVersion",
		with(in.params(), params{"key": in.Key, "versionId": in.VersionID}), nil); err != nil {
		return nil, err
	}
	return params{"deleted": true}, nil
}

// change is what a new list of JSON objects (policy statements, rules)
// removes from the old one and adds to it, in canonical form.
type change struct {
	removed, added []string
}

func (d change) none() bool { return len(d.removed)+len(d.added) == 0 }

func (d change) counts() string {
	return fmt.Sprintf("removes %d, adds %d", len(d.removed), len(d.added))
}

func (d change) details() ([]string, error) {
	var lines []string
	n := 0
	for _, s := range d.removed {
		lines = append(lines, "Removes: "+s)
		n += len(s)
	}
	for _, s := range d.added {
		lines = append(lines, "Adds: "+s)
		n += len(s)
	}
	const maxShown = 6000
	if n > maxShown {
		return nil, errors.New("the change is too long for the user to review here. " +
			"Make it in smaller steps, or ask the user to do it in the Octobucket application")
	}
	return lines, nil
}

func compare(before, after []json.RawMessage) (change, error) {
	old, err := canonicals(before)
	if err != nil {
		return change{}, err
	}
	d := change{removed: old}
	next, err := canonicals(after)
	if err != nil {
		return change{}, err
	}
	for _, s := range next {
		if i := slices.Index(d.removed, s); i >= 0 {
			d.removed = slices.Delete(d.removed, i, i+1)
			continue
		}
		d.added = append(d.added, s)
	}
	return d, nil
}

func canonicals(list []json.RawMessage) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, raw := range list {
		s, err := canonical(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// canonical is a JSON value on one line, its keys sorted and everything but
// printable ASCII escaped, so that a text cannot look like another.
func canonical(raw json.RawMessage) (string, error) {
	v, err := decodeJSON(raw)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode JSON: %w", err)
	}
	return ascii(string(b)), nil
}
