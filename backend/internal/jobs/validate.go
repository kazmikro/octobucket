package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// Problems of a job: the reason of job.validate and the detail of the
// validation errors of job.create and job.update.
const (
	ProblemNameRequired    = "jobNameRequired"
	ProblemMode            = "jobMode"
	ProblemEndpointType    = "jobEndpointType"
	ProblemNotAbsolute     = "jobPathNotAbsolute"
	ProblemNoConnection    = "jobConnectionNotFound"
	ProblemNoBucket        = "jobBucketRequired"
	ProblemSyncUnsupported = "jobSyncUnsupported"
	ProblemBothLocal       = "jobBothLocal"
	ProblemSame            = "jobSame"
	ProblemOverlap         = "jobOverlap"
	ProblemTransfers       = "jobTransfers"
	ProblemRetries         = "jobRetries"
	ProblemBandwidth       = "jobBandwidth"
	ProblemSourceNotFound  = "jobSourceNotFound"
	ProblemMaxDelete       = "jobMaxDelete"
	ProblemKeyNotFound     = "jobKeyNotFound"
	ProblemKeyUnsupported  = "jobKeyUnsupported"
	ProblemDestKeyRequired = "jobDestKeyRequired"
	ProblemChecksumWithKey = "jobChecksumWithKey"
	ProblemFilterPattern   = "jobFilterPattern"
	ProblemFilterDir       = "jobFilterDirPattern"
	ProblemFilterTooMany   = "jobFilterTooMany"
	ProblemFilterSize      = "jobFilterSize"
	ProblemFilterAge       = "jobFilterAge"
	ProblemDeleteExcluded  = "jobDeleteExcludedMode"
	ProblemPathOutside     = "jobPathOutside"
	// ProblemNotDirectory is a local side that is a file, or a destination
	// folder that cannot be created because a file is in its way.
	ProblemNotDirectory = "jobPathNotDirectory"
	// ProblemPrefixUnsupported is a path the storage cannot be addressed
	// with unchanged (in S3: "a//b", "./a", control characters).
	ProblemPrefixUnsupported = "jobPrefixUnsupported"
	// ProblemKeyObjects is a side without a key where jobs cannot use
	// customer keys at all, with objects under it that need one; also the
	// detail of a refused run.
	ProblemKeyObjects = "jobCustomerKeyObjects"
)

func Problems() []string {
	return []string{
		ProblemNameRequired, ProblemMode, ProblemEndpointType, ProblemNotAbsolute,
		ProblemNoConnection, ProblemNoBucket, ProblemSyncUnsupported, ProblemBothLocal,
		ProblemSame, ProblemOverlap, ProblemTransfers, ProblemRetries, ProblemBandwidth,
		ProblemSourceNotFound, ProblemMaxDelete, ProblemKeyNotFound, ProblemKeyUnsupported,
		ProblemDestKeyRequired, ProblemChecksumWithKey, ProblemFilterPattern, ProblemFilterDir,
		ProblemFilterTooMany, ProblemFilterSize, ProblemFilterAge, ProblemDeleteExcluded,
		ProblemPathOutside, ProblemPrefixUnsupported, ProblemNotDirectory, ProblemKeyObjects,
	}
}

// Limit is the range of a numeric option, both ends included.
type Limit struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

func (l Limit) params() map[string]any { return map[string]any{"min": l.Min, "max": l.Max} }

// Limits are the ranges job.validate accepts for the options.
type Limits struct {
	Transfers   Limit `json:"transfers"`
	Retries     Limit `json:"retries"`
	BwLimitMBps Limit `json:"bwLimitMBps"`
	MaxDelete   Limit `json:"maxDelete"`
}

// Defaults are what a new job starts with (job.defaults), and the ranges of
// its options.
type Defaults struct {
	Mode    rclone.Mode    `json:"mode"`
	Options rclone.Options `json:"options"`
	Limits  Limits         `json:"limits"`
}

func DefaultsOf() Defaults {
	return Defaults{Mode: rclone.ModeSync, Options: defaultOptions(), Limits: optionLimits()}
}

func optionLimits() Limits {
	return Limits{
		Transfers:   Limit{Min: 1, Max: 64},
		Retries:     Limit{Min: 0, Max: 10},
		BwLimitMBps: Limit{Min: 0, Max: 10000},
		MaxDelete:   Limit{Min: 0, Max: 1000000},
	}
}

// Validate checks a job as Create does (id "") or as Update does the job
// id, without saving anything. err names the field and the problem
// (rpc.Problemf); warning is a problem that does not stop saving, in the
// same form.
func (m *Manager) Validate(ctx context.Context, id string, in Input) (warning, err error) {
	return m.validate(ctx, id, &in)
}

// validate checks in for Create (id "") or for Update of the job id.
func (m *Manager) validate(ctx context.Context, id string, in *Input) (warning, err error) {
	if err := m.validateInput(ctx, in); err != nil {
		return nil, err
	}
	// Saving and job.validate do not depend on the storage being reachable:
	// only a refusal counts here, a failed check refuses in prepare.
	refused, _ := m.checkDestWrites(ctx, in.Dest)
	if refused == nil {
		return nil, nil
	}
	// Saving writes nothing into the bucket: a saved job keeps its
	// destination editable (renamed, filtered) while the bucket refuses
	// writes, and the refusal stops its runs. A new or moved destination is
	// refused at once.
	if saved, ok := m.savedDest(id); ok && saved == in.Dest {
		return refused, nil
	}
	return nil, refused
}

func (m *Manager) savedDest(id string) (Endpoint, bool) {
	if id == "" {
		return Endpoint{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	j, err := m.find(id)
	if err != nil {
		return Endpoint{}, false
	}
	return j.Dest, true
}

func (m *Manager) validateInput(ctx context.Context, in *Input) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return rpc.Problemf("name", ProblemNameRequired, "name is required")
	}
	switch in.Mode {
	case rclone.ModeSync, rclone.ModeCopy, rclone.ModeMove:
	default:
		return rpc.Problemf("mode", ProblemMode, "mode must be sync, copy or move")
	}
	for _, side := range []struct {
		name string
		e    *Endpoint
	}{{name: "source", e: &in.Source}, {name: "dest", e: &in.Dest}} {
		if err := m.validateEndpoint(ctx, side.name, side.e); err != nil {
			return err
		}
	}
	if in.Source.Type == EndpointLocal && in.Dest.Type == EndpointLocal {
		return rpc.Problemf("dest", ProblemBothLocal, "one side must be a bucket")
	}
	if in.Source == in.Dest {
		return rpc.Problemf("dest", ProblemSame, "source and destination are the same")
	}
	if err := m.checkOverlap(in.Source, in.Dest); err != nil {
		return err
	}
	o := &in.Options
	normalizeOptions(o)
	if err := checkOptions(*o); err != nil {
		return err
	}
	if o.Checksum && (in.Source.KeyID != "" || in.Dest.KeyID != "") {
		// The ETag of an object under a customer key is not the MD5 of its
		// content on every provider (AWS), and rclone silently falls back
		// to sizes when it has no hash to compare.
		return rpc.Problemf("checksum", ProblemChecksumWithKey,
			"checksums cannot be compared for files under a customer key")
	}
	return validateFilters(in)
}

// checkDestWrites asks a bucket destination whether it takes writes now
// (source.WriteGuard). A refusal comes back as a problem of the field dest,
// a failure to tell as err.
func (m *Manager) checkDestWrites(ctx context.Context, d Endpoint) (refused, err error) {
	if !d.inBucket() {
		return nil, nil
	}
	err = m.store.CheckWrites(ctx, d.ConnID, d.Bucket)
	var r *source.WritesRefusedError
	if !errors.As(err, &r) {
		return nil, err
	}
	e := rpc.Problemf("dest", r.Err.Data.Detail, "%s", r.Err.Message)
	return e.WithParams(r.Err.Data.Params), nil
}

func checkOptions(o rclone.Options) error {
	l := optionLimits()
	for _, c := range []struct {
		field, code string
		value       float64
		limit       Limit
	}{
		{field: "transfers", code: ProblemTransfers, value: float64(o.Transfers), limit: l.Transfers},
		{field: "retries", code: ProblemRetries, value: float64(o.Retries), limit: l.Retries},
		{field: "bwLimitMBps", code: ProblemBandwidth, value: o.BwLimitMBps, limit: l.BwLimitMBps},
		{field: "maxDelete", code: ProblemMaxDelete, value: float64(o.MaxDelete), limit: l.MaxDelete},
	} {
		if c.value < float64(c.limit.Min) || c.value > float64(c.limit.Max) {
			return rpc.Problemf(c.field, c.code, "%s must be %d–%d", c.field, c.limit.Min,
				c.limit.Max).WithParams(c.limit.params())
		}
	}
	return nil
}

var filterProblems = map[rclone.FilterReason]string{
	rclone.FilterBadPattern: ProblemFilterPattern,
	rclone.FilterDirPattern: ProblemFilterDir,
	rclone.FilterTooMany:    ProblemFilterTooMany,
	rclone.FilterSize:       ProblemFilterSize,
	rclone.FilterAge:        ProblemFilterAge,
}

func validateFilters(in *Input) error {
	in.Filters.Normalize()
	if err := in.Filters.Validate(); err != nil {
		var fe *rclone.FilterError
		if !errors.As(err, &fe) {
			return err
		}
		e := rpc.Problemf(fe.Field, filterProblems[fe.Reason], "%v", fe)
		switch fe.Reason {
		case rclone.FilterTooMany:
			e.WithParams(map[string]any{"max": rclone.MaxFilterPatterns})
		case rclone.FilterBadPattern:
			e.WithParams(map[string]any{"maxStars": rclone.MaxGlobStars})
		}
		return e
	}
	if in.Filters.DeleteExcluded && in.Mode != rclone.ModeSync {
		return rpc.Problemf("filters.deleteExcluded", ProblemDeleteExcluded,
			"only a sync deletes excluded files")
	}
	return nil
}

// validateEndpoint checks and normalizes one side of a job.
func (m *Manager) validateEndpoint(ctx context.Context, field string, e *Endpoint) error {
	switch e.Type {
	case EndpointLocal:
		e.Path = filepath.Clean(e.Path)
		if !filepath.IsAbs(e.Path) {
			return rpc.Problemf(field, ProblemNotAbsolute,
				"%s folder must be an absolute path", field)
		}
		if e.KeyID != "" {
			return rpc.Problemf(field, ProblemKeyUnsupported,
				"a local folder has no encryption keys")
		}
		*e = Endpoint{Type: EndpointLocal, Path: e.Path}
		if err := checkLocal(field, e.Path); err != nil {
			return err
		}
	case EndpointConnection:
		c, err := m.conns.Get(e.ConnID)
		if err != nil {
			return rpc.Problemf(field, ProblemNoConnection, "%s connection not found", field)
		}
		ok, err := m.conns.Available(e.ConnID, source.FeatureSync)
		if err != nil {
			return err
		}
		if !ok {
			return rpc.Problemf(field, ProblemSyncUnsupported,
				"the provider of the %s connection cannot sync", field)
		}
		buckets, err := m.conns.Available(e.ConnID, source.FeatureBuckets)
		if err != nil {
			return err
		}
		switch {
		case buckets && e.Bucket == "":
			return rpc.Problemf(field, ProblemNoBucket, "%s bucket is required", field)
		case !buckets:
			e.Bucket = ""
		}
		normalize := m.conns.NormalizePrefix
		if e.PrefixTyped {
			normalize = m.conns.NormalizeTypedPrefix
		}
		prefix, err := normalize(c, e.Prefix)
		switch {
		case errors.Is(err, source.ErrPathOutside):
			return rpc.Problemf(field, ProblemPathOutside, "%s path leaves the connection", field)
		case errors.Is(err, source.ErrPrefixUnsupported):
			return rpc.Problemf(field, ProblemPrefixUnsupported,
				"%s path cannot be used as it is", field)
		case err != nil:
			return err
		}
		if prefix != "" {
			prefix += "/"
		}
		*e = Endpoint{
			Type: EndpointConnection, ConnID: e.ConnID, Bucket: e.Bucket, Prefix: prefix,
			KeyID: e.KeyID,
		}
		if err := m.validateKey(ctx, field, e); err != nil {
			return err
		}
	default:
		return rpc.Problemf(field, ProblemEndpointType,
			"%s type must be local or connection", field)
	}
	return nil
}

// checkLocal checks a local side as it is on disk now: a source folder must
// exist; a destination folder may not exist yet (rclone creates it), but no
// file may stand where it or a folder above it would be.
func checkLocal(field, path string) error {
	st, err := os.Stat(path)
	if field == "source" {
		switch {
		case err != nil:
			return rpc.Problemf(field, ProblemSourceNotFound, "source folder %s does not exist", path)
		case !st.IsDir():
			return rpc.Problemf(field, ProblemNotDirectory, "source %s is not a folder", path)
		}
		return nil
	}
	for p := path; err != nil; st, err = os.Stat(p) {
		parent := filepath.Dir(p)
		if parent == p {
			return nil
		}
		p = parent
	}
	if !st.IsDir() {
		return rpc.Problemf(field, ProblemNotDirectory, "%s %s is not a folder", field, path)
	}
	return nil
}

// checkOverlap rejects two connection sides of which one is inside the
// other: in the same bucket, or in the same storage of a kind without
// buckets, also through connections with different roots. rclone cannot see
// this itself: the remotes are always named SRC and DST, so its overlap
// check never matches, and e.g. sync bucket/a/b/ → bucket/a/ deletes the
// source. Sides starting in different login folders are not compared: only
// the server knows these folders (checkOverlapOnServer).
func (m *Manager) checkOverlap(a, b Endpoint) error {
	pa, pb, ok := m.storagePaths(a, b)
	if !ok || pa.login != pb.login {
		return nil
	}
	return overlap(pa, pb)
}

// checkOverlapOnServer is checkOverlap before a dry run or a run: sides
// starting in different login folders are compared by the folders the
// server resolves. A server that cannot be asked refuses the run: skipping
// the check could let a sync delete its own source.
func (m *Manager) checkOverlapOnServer(ctx context.Context, a, b Endpoint) error {
	pa, pb, ok := m.storagePaths(a, b)
	if !ok {
		return nil
	}
	if pa.login != pb.login {
		var err error
		if pa, err = m.resolvePath(ctx, a, pa); err != nil {
			return err
		}
		if pb, err = m.resolvePath(ctx, b, pb); err != nil {
			return err
		}
	}
	return overlap(pa, pb)
}

func overlap(pa, pb storagePath) error {
	if within(pa.dir, pb.dir) || within(pb.dir, pa.dir) {
		return rpc.Problemf("dest", ProblemOverlap,
			"source and destination overlap: one is inside the other")
	}
	return nil
}

// storagePath is where a connection side is: its storage, and its folder in
// it as "a/b/" ("" for the top), from the login folder named login when
// that is not "".
type storagePath struct {
	key   string
	login string
	dir   string
}

// storagePaths are the places of two sides that may overlap: connections
// to one storage, in the same bucket.
func (m *Manager) storagePaths(a, b Endpoint) (storagePath, storagePath, bool) {
	pa, okA := m.storagePath(a)
	pb, okB := m.storagePath(b)
	if !okA || !okB || pa.key != pb.key || a.Bucket != b.Bucket {
		return storagePath{}, storagePath{}, false
	}
	return pa, pb, true
}

func (m *Manager) storagePath(e Endpoint) (storagePath, bool) {
	if e.Type != EndpointConnection {
		return storagePath{}, false
	}
	c, err := m.conns.Get(e.ConnID)
	if err != nil {
		return storagePath{}, false
	}
	return storagePath{
		key: m.conns.StorageKey(c), login: m.conns.LoginRoot(c),
		dir: joinDir(m.conns.StorageRoot(c), e.Prefix),
	}, true
}

// resolvePath places a side that starts in a login folder by the folder the
// server resolves.
func (m *Manager) resolvePath(ctx context.Context, e Endpoint, p storagePath) (storagePath, error) {
	if p.login == "" {
		return p, nil
	}
	t, err := m.conns.Target(ctx, e.ConnID)
	if err != nil {
		return storagePath{}, err
	}
	rt, _ := m.providers.Runtime(t.Provider.Kind())
	rr, ok := rt.(source.RootResolver)
	if !ok {
		return storagePath{}, rpc.Errorf(rpc.KindNotImplemented,
			"the folder connection %q starts in cannot be found", t.Name)
	}
	root, err := rr.ResolveRoot(ctx, t)
	if err != nil {
		return storagePath{}, err
	}
	return storagePath{key: p.key, dir: joinDir(root, e.Prefix)}, nil
}

// joinDir is a folder as "a/b/" ("" for the top) of its parts.
func joinDir(parts ...string) string {
	var dir string
	for _, part := range parts {
		if part = strings.Trim(part, "/"); part != "" {
			dir += part + "/"
		}
	}
	return dir
}

// within reports whether folder inner ("a/b/") is outer or inside it; with
// the trailing "/" a prefix match ends on an element boundary, so "a/bc/"
// is not within "a/b/".
func within(inner, outer string) bool { return strings.HasPrefix(inner, outer) }

func normalizeOptions(o *rclone.Options) {
	// The delete threshold is not a transfer option: setting only it still
	// means "default transfer options".
	transferOpts := *o
	transferOpts.MaxDelete = 0
	if transferOpts == (rclone.Options{}) {
		maxDelete := o.MaxDelete
		*o = defaultOptions()
		o.MaxDelete = maxDelete
	}
	if o.Transfers == 0 {
		o.Transfers = defaultOptions().Transfers
	}
}

// defaultOptions returns the options that replace ones left entirely unset;
// a zero Transfers alone gets their Transfers.
func defaultOptions() rclone.Options { return rclone.Options{Transfers: 4, Retries: 3} }
