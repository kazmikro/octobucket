package mcp

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type endpointInput struct {
	Type   string `json:"type" jsonschema:"local or connection"`
	Path   string `json:"path,omitempty" jsonschema:"local: absolute folder on this computer"`
	ConnID string `json:"connectionId,omitempty" jsonschema:"connection: its id"`
	Bucket string `json:"bucket,omitempty" jsonschema:"connection: the bucket, where it has buckets"`
	Prefix string `json:"prefix,omitempty" jsonschema:"connection: folder, ending in /; empty for the top"`
	KeyID  string `json:"keyId,omitempty" jsonschema:"connection: saved encryption key"`
}

type createJobInput struct {
	Name    string         `json:"name" jsonschema:"name of the job"`
	Mode    string         `json:"mode" jsonschema:"copy (adds and updates), sync (also deletes what the source lacks) or move (removes the sources)"`
	Source  endpointInput  `json:"source"`
	Dest    endpointInput  `json:"dest" jsonschema:"at least one side must be a connection"`
	Options map[string]any `json:"options,omitempty" jsonschema:"transfers, bwLimitMBps, retries, checksum, maxDelete"`
	Filters map[string]any `json:"filters,omitempty" jsonschema:"include, exclude (rclone globs), minSizeBytes, maxSizeBytes, minAgeSeconds, maxAgeSeconds, deleteExcluded"`
}

type jobInput struct {
	ID string `json:"id" jsonschema:"id of the job, from list_jobs"`
}

func jobTools() []tool {
	return []tool{
		{
			name: "list_jobs", title: "List sync jobs",
			about:  "Lists the saved sync jobs with the state of their last run and their preview.",
			effect: reads, asks: neverAsks, methods: []string{"job.list"},
			add: run(func(ctx context.Context, c *call, _ noInput) (any, error) {
				list, err := c.get(ctx, "job.list", nil)
				if err != nil {
					return nil, err
				}
				jobs, _ := list["items"].([]any)
				for _, j := range jobs {
					if j, ok := j.(map[string]any); ok {
						shorten(j["plan"], 10)
					}
				}
				return params{"jobs": nonNil(jobs)}, nil
			}),
		},
		{
			name: "create_job", title: "Create sync job",
			about:  "Saves a job that copies, syncs or moves a folder with rclone. It does not run: preview_job, then run_job.",
			effect: writes, asks: neverAsks, methods: []string{"job.create"},
			add: run(createJob),
		},
		{
			name: "preview_job", title: "Preview sync job",
			about:  "Works out what a run of the job would add, update and delete, without changing anything.",
			effect: reads, asks: neverAsks, methods: []string{"job.dryRun"},
			add: run(func(ctx context.Context, c *call, in jobInput) (any, error) {
				plan, err := c.get(ctx, "job.dryRun", params{"id": in.ID})
				shorten(plan, 100)
				return plan, err
			}),
		},
		{
			name: "run_job", title: "Run sync job",
			about: "Runs a job that has a fresh preview (preview_job). Asks the user first, showing the preview." +
				" Follow it with list_jobs. When the Octobucket application is not open, it stops with this session.",
			effect: writes, asks: alwaysAsks, methods: []string{"connection.list", "job.get", "job.run"},
			add: run(runJob),
		},
	}
}

// shorten keeps the first items of a plan, which has up to 1000: its counts
// cover them all.
func shorten(plan any, keep int) {
	p, ok := plan.(map[string]any)
	if !ok {
		return
	}
	if list, ok := p["items"].([]any); ok && len(list) > keep {
		p["items"], p["truncated"] = list[:keep], true
	}
}

func createJob(ctx context.Context, c *call, in createJobInput) (any, error) {
	p := params{"name": in.Name, "mode": in.Mode, "source": in.Source, "dest": in.Dest}
	if in.Options != nil {
		p["options"] = in.Options
	}
	if in.Filters != nil {
		p["filters"] = in.Filters
	}
	return c.get(ctx, "job.create", p)
}

type jobPlan struct {
	At                 time.Time `json:"at"`
	Add                int       `json:"add"`
	Update             int       `json:"update"`
	Delete             int       `json:"delete"`
	DeleteSource       int       `json:"deleteSource"`
	DeleteDirs         int       `json:"deleteDirs"`
	Bytes              int64     `json:"bytes"`
	DeletesRecoverable bool      `json:"deletesRecoverable"`
	SourceEmpty        bool      `json:"sourceEmpty"`
	ConfirmReason      string    `json:"confirmReason"`
	ExpiresAt          time.Time `json:"expiresAt"`
}

type job struct {
	Name   string        `json:"name"`
	Mode   string        `json:"mode"`
	Source endpointInput `json:"source"`
	Dest   endpointInput `json:"dest"`
	Plan   *jobPlan      `json:"plan"`
}

func (c *call) endpoint(ctx context.Context, e endpointInput) (string, error) {
	if e.Type == "local" {
		return "local folder " + quoted(e.Path), nil
	}
	conn, err := c.connName(ctx, e.ConnID)
	if err != nil {
		return "", err
	}
	place := placeRef{connRef: connRef{ConnID: e.ConnID}, Bucket: e.Bucket}
	return fmt.Sprintf("%s of %s, connection %s", folderName(e.Prefix), place.name(conn), quoted(conn)), nil
}

func runJob(ctx context.Context, c *call, in jobInput) (any, error) {
	var j job
	if err := c.rpc(ctx, "job.get", params{"id": in.ID}, &j); err != nil {
		return nil, err
	}
	// The backend insists on a preview for a sync only; the person has
	// nothing to judge any run by without one.
	if j.Plan == nil || !time.Now().Before(j.Plan.ExpiresAt) {
		return nil, errors.New("the job has no fresh preview: call preview_job first")
	}
	source, err := c.endpoint(ctx, j.Source)
	if err != nil {
		return nil, err
	}
	dest, err := c.endpoint(ctx, j.Dest)
	if err != nil {
		return nil, err
	}
	q := question{
		title: fmt.Sprintf("Add %d, update %d, delete %d files (%s): run %s job %s?",
			j.Plan.Add, j.Plan.Update, j.Plan.Delete, size(j.Plan.Bytes), quoted(j.Mode), quoted(j.Name)),
		details: []string{"To: " + dest, "From: " + source},
		state:   j.Plan.At.String(),
	}
	if j.Plan.SourceEmpty {
		q.warnings = append(q.warnings, "the source has no files, is its disk mounted?")
	}
	if j.Plan.Delete > 0 && !j.Plan.DeletesRecoverable {
		q.warnings = append(q.warnings, fmt.Sprintf("%d deleted files cannot be restored", j.Plan.Delete))
	}
	if j.Plan.DeleteSource > 0 {
		q.warnings = append(q.warnings, fmt.Sprintf("%d files are removed from the source", j.Plan.DeleteSource))
	}
	if j.Plan.DeleteDirs > 0 {
		q.warnings = append(q.warnings, fmt.Sprintf("%d folders are removed", j.Plan.DeleteDirs))
	}
	if err := c.confirm(q); err != nil {
		return nil, err
	}
	p := params{"id": in.ID}
	if j.Plan.ConfirmReason != "" {
		p["confirmDeletes"] = j.Plan.Delete
	}
	return c.get(ctx, "job.run", p)
}
