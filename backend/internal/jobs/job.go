package jobs

import (
	"maps"
	"slices"
	"time"

	"octobucket/backend/internal/rclone"
)

type EndpointType string

const (
	EndpointLocal EndpointType = "local"
	// EndpointConnection is a place in the storage of a connection: a bucket
	// and a prefix for kinds with buckets, a path (Prefix) for the others.
	EndpointConnection EndpointType = "connection"
)

// Endpoint is one side of a job.
type Endpoint struct {
	Type   EndpointType `json:"type"`
	Path   string       `json:"path,omitempty"`
	ConnID string       `json:"connectionId,omitempty"`
	Bucket string       `json:"bucket,omitempty"`
	// Prefix ends with "/" unless empty (the whole bucket or connection).
	Prefix string `json:"prefix,omitempty"`
	// PrefixTyped marks, in the input of a job only, a Prefix a person
	// typed: the kind reads it as text (in a path "\" separates folders).
	// Without it Prefix is an address already, as a listing or a saved job
	// gave it, and names the same folder after validation. A job never
	// keeps the mark.
	PrefixTyped bool `json:"prefixTyped,omitempty"`
	// KeyID is the saved SSE-C key the side is read (source) or written
	// (destination) with; "" for none.
	KeyID string `json:"keyId,omitempty"`
}

func (e Endpoint) String() string {
	switch {
	case e.Type == EndpointLocal:
		return e.Path
	case e.Bucket == "":
		return "/" + e.Prefix
	}
	return e.Bucket + "/" + e.Prefix
}

// inBucket tells a side in a bucket: what bucket versioning, encryption
// keys and the catalog of written objects are about.
func (e Endpoint) inBucket() bool { return e.Type == EndpointConnection && e.Bucket != "" }

// Run is the latest run of a job.
type Run struct {
	State    State              `json:"state"`
	Started  *time.Time         `json:"started,omitempty"`
	Finished *time.Time         `json:"finished,omitempty"`
	Stats    rclone.Stats       `json:"stats"`
	Errors   []rclone.FileError `json:"errors"`
	// Skipped is what the run left out of the source without an error:
	// a run that finished may still not have copied everything.
	Skipped rclone.SkipReport `json:"skipped"`
	Message string            `json:"message,omitempty"`
	// Detail is a code the UI translates in place of Message.
	Detail string `json:"detail,omitempty"`
	// Verify is the read-back of the files written under the destination
	// key (nil when the destination has none).
	Verify *Verify `json:"verify,omitempty"`
}

// PlanSummary is the latest dry run: rclone's plan plus what the backend
// knows about the destination.
type PlanSummary struct {
	At           time.Time          `json:"at"`
	Add          int                `json:"add"`
	Update       int                `json:"update"`
	Delete       int                `json:"delete"`
	Same         int                `json:"same"`
	DeleteSource int                `json:"deleteSource,omitempty"`
	DeleteDirs   int                `json:"deleteDirs,omitempty"`
	Bytes        int64              `json:"bytes"`
	Items        []rclone.PlanItem  `json:"items"`
	Truncated    bool               `json:"truncated"`
	Errors       []rclone.FileError `json:"errors"`
	// Skipped is what the run would leave out of the source.
	Skipped rclone.SkipReport `json:"skipped"`
	// DeletesRecoverable reports that the destination bucket has versioning
	// enabled, so deletions become delete markers.
	DeletesRecoverable bool `json:"deletesRecoverable"`
	// SourceEmpty reports that a sync would delete and has no source file to
	// copy or keep — typically an unmounted disk or a wrong source folder.
	SourceEmpty bool `json:"sourceEmpty,omitempty"`
	// OverThreshold reports that a sync would delete more files than
	// Options.MaxDelete.
	OverThreshold bool `json:"overThreshold"`
	// ConfirmReason is why job.run needs confirmDeletes equal to Delete, a
	// Detail code; "" when it needs none.
	ConfirmReason string `json:"confirmReason,omitempty"`
	// ExpiresAt is when the dry run stops allowing a sync to start
	// (At + MaxPlanAge).
	ExpiresAt time.Time `json:"expiresAt"`
	// KeyChecks are what reading the bucket sides with the job's keys has
	// shown (none when keys do not matter for the job).
	KeyChecks []KeyCheck `json:"keyChecks,omitempty"`
	// Basis is what the dry run was made of (Manager.planBasis): the plan
	// counts only while the job has the same. Saved, never sent to clients.
	Basis     string            `json:"basis,omitempty"`
	Canonical map[string]string `json:"canonical,omitempty"`
}

type Job struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Mode    rclone.Mode    `json:"mode"`
	Source  Endpoint       `json:"source"`
	Dest    Endpoint       `json:"dest"`
	Options rclone.Options `json:"options"`
	Filters rclone.Filters `json:"filters,omitzero"`
	Run     Run            `json:"run"`
	Plan    *PlanSummary   `json:"plan,omitempty"`
	// CanRun is whether job.run would start the job now; RunBlocked is why
	// not, a Detail code. Both are derived for every answer and job.event
	// (view) and never saved.
	CanRun     bool   `json:"canRun,omitempty"`
	RunBlocked string `json:"runBlocked,omitempty"`
}

type Input struct {
	Name    string         `json:"name"`
	Mode    rclone.Mode    `json:"mode"`
	Source  Endpoint       `json:"source"`
	Dest    Endpoint       `json:"dest"`
	Options rclone.Options `json:"options"`
	Filters rclone.Filters `json:"filters,omitzero"`
}

type State string

const (
	StateIdle        State = "idle"
	StateQueued      State = "queued"
	StateRunning     State = "running"
	StateDone        State = "done"
	StateFailed      State = "failed"
	StateCanceled    State = "canceled"
	StateInterrupted State = "interrupted" // the backend stopped while running
)

// MaxPlanAge is how long a dry run allows a sync to start. A sync deletes at
// most as many files as its dry run showed (rclone --max-delete).
const MaxPlanAge = 30 * time.Minute

func clone(j *Job) Job {
	c := *j
	c.Filters = j.Filters.Clone()
	c.Run.Errors = slices.Clone(j.Run.Errors)
	c.Run.Skipped = j.Run.Skipped.Clone()
	if j.Run.Verify != nil {
		v := *j.Run.Verify
		v.Failed = slices.Clone(v.Failed)
		c.Run.Verify = &v
	}
	if c.Run.Errors == nil {
		c.Run.Errors = []rclone.FileError{}
	}
	if j.Plan != nil {
		p := *j.Plan
		p.Items = slices.Clone(p.Items)
		p.Errors = slices.Clone(p.Errors)
		p.Skipped = p.Skipped.Clone()
		p.KeyChecks = slices.Clone(p.KeyChecks)
		p.Canonical = maps.Clone(p.Canonical)
		c.Plan = &p
	}
	return c
}

// view is a job as answers and events show it; basis is the job's
// planBasis now.
func view(j *Job, now time.Time, basis string) Job {
	c := clone(j)
	if c.Plan != nil {
		c.Plan.Basis = ""
		c.Plan.Canonical = nil
	}
	c.RunBlocked = runBlock(j, now, basis)
	c.CanRun = c.RunBlocked == ""
	return c
}

// runBlock is the detail job.run refuses the job with now ("" if it starts
// it), leaving out the confirmation of deletions the user gives with it.
func runBlock(j *Job, now time.Time, basis string) string {
	if j.Run.State == StateQueued || j.Run.State == StateRunning {
		return DetailActive
	}
	return planBlock(j, now, basis)
}

// planBlock refuses a sync without a dry run that has not expired and was
// made of what the job is now (basis).
func planBlock(j *Job, now time.Time, basis string) string {
	switch {
	case j.Mode != rclone.ModeSync:
		return ""
	case j.Plan == nil:
		return DetailNoDryRun
	case j.Plan.Basis != basis, !now.Before(planExpiry(j.Plan)):
		return DetailDryRunStale
	}
	return ""
}

func planExpiry(p *PlanSummary) time.Time { return p.At.Add(MaxPlanAge) }

func newPlanSummary(at time.Time, p rclone.Plan) PlanSummary {
	return PlanSummary{
		At:           at,
		Add:          p.Add,
		Update:       p.Update,
		Delete:       p.Delete,
		Same:         p.Same,
		DeleteSource: p.DeleteSource,
		DeleteDirs:   p.DeleteDirs,
		Bytes:        p.Bytes,
		Items:        p.Items,
		Truncated:    p.Truncated,
		Errors:       p.Errors,
		Skipped:      p.Skipped.Clone(),
	}
}

// annotate fills in what the backend derives from a dry run and its job.
func annotate(p *PlanSummary, mode rclone.Mode, o rclone.Options) {
	p.ExpiresAt = planExpiry(p)
	p.SourceEmpty = sourceEmpty(p, mode)
	p.OverThreshold = overThreshold(p, mode, o)
	p.ConfirmReason = confirmReason(p, mode, o)
}

// MinMostDeleted is the fewest deletions DetailMostDeleted asks to confirm:
// a small folder may well lose most of its files in a sync.
const MinMostDeleted = 10

// confirmReason is why a sync with plan p runs only once the user confirmed
// the number of its deletions ("" if it needs none).
//
// The comparison of the dry run covers every file of the destination the
// sync acts on (those the job's filters select): kept (Same), overwritten
// (Update) or deleted (Delete).
func confirmReason(p *PlanSummary, mode rclone.Mode, o rclone.Options) string {
	switch {
	case mode != rclone.ModeSync || p.Delete == 0:
		return ""
	case sourceEmpty(p, mode):
		return DetailSourceEmpty
	case p.Delete >= MinMostDeleted && p.Delete > p.Same+p.Update:
		return DetailMostDeleted
	case overThreshold(p, mode, o):
		return DetailTooManyDeletes
	}
	return ""
}

// sourceEmpty: rclone compares files only, so a source of empty folders is
// empty too, as is one none of whose files the filters select.
func sourceEmpty(p *PlanSummary, mode rclone.Mode) bool {
	return mode == rclone.ModeSync && p.Delete > 0 && p.Add+p.Update+p.Same == 0
}

func overThreshold(p *PlanSummary, mode rclone.Mode, o rclone.Options) bool {
	return mode == rclone.ModeSync && o.MaxDelete > 0 && p.Delete > o.MaxDelete
}
