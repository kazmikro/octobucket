package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

const (
	onConflictReplace = "replace"
	modeMove          = "move"
)

const needsReplace = " requiresReplace in the answer: nothing was started, since this storage cannot promise " +
	"to keep an existing object; call again with onConflict replace, which asks the user."

const runsWhileConnected = " It runs in the background: follow it with list_operations. " +
	"When the Octobucket application is not open, it stops with this session."

type uploadInput struct {
	placeRef

	LocalPaths []string `json:"localPaths" jsonschema:"absolute paths of files and folders on this computer"`
	Prefix     string   `json:"prefix,omitempty" jsonschema:"folder to upload into, ending in /; empty for the top"`
	OnConflict string   `json:"onConflict,omitempty" jsonschema:"existing objects: ask (default; reports them and uploads nothing of that path), skip or replace"`
}

type downloadInput struct {
	placeRef

	Key       string `json:"key,omitempty" jsonschema:"object to download"`
	VersionID string `json:"versionId,omitempty" jsonschema:"a version of the object instead of the current one"`
	Prefix    string `json:"prefix,omitempty" jsonschema:"folder to download instead of an object, ending in /"`
	Folder    string `json:"folder" jsonschema:"absolute path of an existing folder on this computer; nothing in it is replaced"`
}

type copyInput struct {
	placeRef

	Prefix     string   `json:"prefix,omitempty" jsonschema:"folder the selection is in, ending in /; copies keep their path below it"`
	Keys       []string `json:"keys,omitempty" jsonschema:"objects to copy: full keys under prefix"`
	Prefixes   []string `json:"prefixes,omitempty" jsonschema:"folders to copy: full prefixes under prefix, each ending in /"`
	DestConnID string   `json:"destConnectionId,omitempty" jsonschema:"another connection to copy into"`
	DestBucket string   `json:"destBucket,omitempty" jsonschema:"bucket to copy into; leave out where the destination has none"`
	DestPrefix string   `json:"destPrefix,omitempty" jsonschema:"folder to copy into, ending in /; empty for the top"`
	Mode       string   `json:"mode,omitempty" jsonschema:"copy (default) or move, which removes the sources"`
	OnConflict string   `json:"onConflict,omitempty" jsonschema:"existing objects: ask (default; reports them and copies nothing), skip or replace"`
}

type cancelInput struct {
	Type string `json:"type" jsonschema:"transfer, copy or job"`
	ID   string `json:"id" jsonschema:"id from list_operations or list_jobs"`
}

func operationTools() []tool {
	return []tool{
		{
			name: "upload", title: "Upload files",
			about: "Uploads local files and folders. Replacing existing objects asks the user first." +
				needsReplace + runsWhileConnected,
			effect: writes, asks: sometimesAsks, methods: []string{"connection.list", "transfer.upload"},
			add: run(upload),
		},
		{
			name: "download", title: "Download files",
			about:  "Downloads an object or a folder into a local folder under a free name." + runsWhileConnected,
			effect: writes, asks: neverAsks,
			methods: []string{"transfer.download", "transfer.downloadFolder"},
			add:     run(download),
		},
		{
			name: "copy_objects", title: "Copy or move objects",
			about: "Copies or moves objects and folders within a connection or into another one. " +
				"Moving, and replacing existing objects, ask the user first." + needsReplace + runsWhileConnected,
			effect: writes, asks: sometimesAsks,
			methods: []string{"connection.list", "object.count", "copy.check", "copy.start"},
			add:     run(copyObjects),
		},
		{
			name: "list_operations", title: "Show running operations",
			about: "Shows uploads, downloads and copies, running and finished; of many, the 50 that matter most and " +
				"how many there are ByState. earlier lists finished ones " +
				"of a backend that has ended; they cannot be canceled. Sync jobs are in list_jobs.",
			effect: reads, asks: neverAsks, methods: []string{"transfer.list", "copy.list"},
			add: run(listOperations),
		},
		{
			name: "cancel_operation", title: "Cancel an operation",
			about:  "Stops a running upload, download, copy or sync job. What it has done stays.",
			effect: writes, asks: neverAsks,
			methods: []string{"transfer.cancel", "copy.cancel", "job.cancel"},
			add:     run(cancelOperation),
		},
	}
}

func upload(ctx context.Context, c *call, in uploadInput) (any, error) {
	if len(in.LocalPaths) == 0 {
		return nil, errors.New("give localPaths to upload")
	}
	if in.OnConflict == onConflictReplace {
		conn, err := c.connName(ctx, in.ConnID)
		if err != nil {
			return nil, err
		}
		if err := c.confirm(question{
			title:    fmt.Sprintf("Upload %d files or folders into %s?", len(in.LocalPaths), in.name(conn)),
			warnings: []string{"files of the same names are replaced"},
			conn:     conn,
			details:  append([]string{"Into: " + folderName(in.Prefix)}, quotedList(in.LocalPaths)...),
		}); err != nil {
			return nil, err
		}
	}
	p := with(in.params(), params{"prefix": in.Prefix, "localPaths": in.LocalPaths})
	if in.OnConflict != "" {
		p["onConflict"] = in.OnConflict
	}
	return c.startTransfers(ctx, "transfer.upload", p)
}

func folderName(prefix string) string {
	if prefix == "" {
		return "the top"
	}
	return "folder " + quoted(prefix)
}

func download(ctx context.Context, c *call, in downloadInput) (any, error) {
	switch {
	case (in.Key == "") == (in.Prefix == ""):
		return nil, errors.New("give either key or prefix")
	case in.Prefix != "" && in.VersionID != "":
		return nil, errors.New("versionId belongs to a key: a folder is downloaded as it is now")
	case in.Prefix != "":
		return c.startTransfers(ctx, "transfer.downloadFolder",
			with(in.params(), params{"prefix": in.Prefix, "folder": in.Folder}))
	}
	return c.get(ctx, "transfer.download",
		with(in.params(), params{"key": in.Key, "versionId": in.VersionID, "folder": in.Folder}))
}

func copyObjects(ctx context.Context, c *call, in copyInput) (any, error) {
	if in.Mode == "" {
		in.Mode = "copy"
	}
	p := with(in.params(), params{
		"prefix": in.Prefix, "keys": nonNil(in.Keys), "prefixes": nonNil(in.Prefixes),
		"destBucket": in.DestBucket, "destPrefix": in.DestPrefix, "mode": in.Mode,
	})
	if in.DestConnID != "" {
		p["destConnectionId"] = in.DestConnID
	}
	var check struct {
		Field  string         `json:"field"`
		Reason string         `json:"reason"`
		Params map[string]any `json:"params"`
	}
	if err := c.rpc(ctx, "copy.check", p, &check); err != nil {
		return nil, err
	}
	if check.Reason != "" {
		return nil, fmt.Errorf("this cannot be done: %s (field %s) %v", check.Reason, check.Field, check.Params)
	}
	if in.Mode == modeMove || in.OnConflict == onConflictReplace {
		if err := confirmCopy(ctx, c, in); err != nil {
			return nil, err
		}
	}
	if in.OnConflict != "" {
		p["onConflict"] = in.OnConflict
	}
	return c.get(ctx, "copy.start", p)
}

func confirmCopy(ctx context.Context, c *call, in copyInput) error {
	conn, err := c.connName(ctx, in.ConnID)
	if err != nil {
		return err
	}
	dest := placeRef{connRef: in.connRef, Bucket: in.DestBucket}
	destConn := conn
	if in.DestConnID != "" {
		dest.ConnID = in.DestConnID
		if destConn, err = c.connName(ctx, in.DestConnID); err != nil {
			return err
		}
	}
	verb := "Copy"
	if in.Mode == modeMove {
		verb = "Move"
	}
	total, details, err := c.selection(ctx, in.placeRef, in.Keys, in.Prefixes)
	if err != nil {
		return err
	}
	to := "To: " + folderName(in.DestPrefix) + " of " + dest.name(destConn)
	if destConn != conn {
		to += ", connection " + quoted(destConn)
	}
	details = append([]string{to, "From: " + in.name(conn)}, details...)
	var warnings []string
	if in.Mode == modeMove {
		warnings = append(warnings, "the sources are removed")
	}
	if in.OnConflict == onConflictReplace {
		warnings = append(warnings, "files of the same names are replaced")
	}
	return c.confirm(question{
		title:    fmt.Sprintf("%s %s to %s?", verb, total, dest.name(destConn)),
		warnings: warnings,
		conn:     conn,
		details:  details,
	})
}

// maxOperations: a folder is one transfer per file, too many for a model.
const maxOperations = 50

// startTransfers names only the first of the transfers it starts.
func (c *call) startTransfers(ctx context.Context, method string, p params) (map[string]any, error) {
	out, err := c.get(ctx, method, p)
	if err != nil {
		return nil, err
	}
	if items, _ := out["items"].([]any); len(items) > maxOperations {
		out["items"], out["itemsTotal"] = items[:maxOperations], len(items)
	}
	return out, nil
}

func operationState(op any) string {
	m, _ := op.(map[string]any)
	state, _ := m["state"].(string)
	return state
}

func byState(ops []any) map[string]int {
	n := make(map[string]int)
	for _, op := range ops {
		n[operationState(op)]++
	}
	return n
}

// firstOperations keeps those a model has to know of: what runs, what
// failed, what waits, then the latest of the others.
func firstOperations(ops []any) []any {
	rank := func(op any) int {
		if i := slices.Index([]string{"running", "failed", "queued"}, operationState(op)); i >= 0 {
			return i
		}
		return 3
	}
	if len(ops) <= maxOperations {
		return nonNil(ops)
	}
	ops = slices.Clone(ops)
	slices.Reverse(ops)
	slices.SortStableFunc(ops, func(a, b any) int { return rank(a) - rank(b) })
	return ops[:maxOperations]
}

func listOperations(ctx context.Context, c *call, _ noInput) (any, error) {
	transfers, err := c.get(ctx, "transfer.list", nil)
	if err != nil {
		return nil, err
	}
	copies, err := c.get(ctx, "copy.list", nil)
	if err != nil {
		return nil, err
	}
	out := params{}
	for name, list := range map[string]any{"transfers": transfers["items"], "copies": copies["items"]} {
		items, _ := list.([]any)
		if len(items) > maxOperations {
			out[name+"ByState"] = byState(items)
		}
		out[name] = firstOperations(items)
	}
	if e := c.backend.Earlier(); len(e.Transfers)+len(e.Copies) > 0 {
		out["earlier"] = e
	}
	return out, nil
}

func cancelOperation(ctx context.Context, c *call, in cancelInput) (any, error) {
	if !slices.Contains([]string{"transfer", "copy", "job"}, in.Type) {
		return nil, errors.New("type must be transfer, copy or job")
	}
	if err := c.rpc(ctx, in.Type+".cancel", params{"id": in.ID}, nil); err != nil {
		return nil, err
	}
	return params{"canceled": true}, nil
}
