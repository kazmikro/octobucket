package jobs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"octobucket/backend/internal/rclone"
)

// Earlier bases identify plans computed from line-delimited reports.
const planFormat = "2:"

// planBasis is what a dry run of the job is made of: its definition and
// what each connection side addresses (another server, root or user reaches
// other files under the same bucket and prefix). The name is not part of it.
func (m *Manager) planBasis(j *Job) string {
	data, _ := json.Marshal(struct {
		Mode    rclone.Mode
		Source  Endpoint
		Dest    Endpoint
		Options rclone.Options
		Filters rclone.Filters
		Storage [2]string
	}{
		Mode: j.Mode, Source: j.Source, Dest: j.Dest, Options: j.Options, Filters: j.Filters,
		Storage: [2]string{m.sideStorage(j.Source), m.sideStorage(j.Dest)},
	})
	sum := sha256.Sum256(data)
	return planFormat + hex.EncodeToString(sum[:])
}

// sideStorage is what a connection side addresses ("" for a folder): its
// storage and root, and the settings of the connection as they are. Which
// of them decide the files it reaches (the user of a login folder or a
// chroot, the account of an access key) only its kind knows, and a plan
// kept over a change of them could delete what it never showed; one
// outdated by a setting that changes nothing only costs another dry run.
// Secrets are not part of it: they prove who the settings name.
func (m *Manager) sideStorage(e Endpoint) string {
	if e.Type != EndpointConnection {
		return ""
	}
	c, err := m.conns.Get(e.ConnID)
	if err != nil {
		return "missing"
	}
	return strings.Join([]string{
		m.conns.StorageKey(c), m.conns.StorageRoot(c), c.Provider, string(c.Settings),
	}, "\x00")
}

// viewLocked is view with the job's basis now.
func (m *Manager) viewLocked(j *Job, now time.Time) Job {
	var basis string
	if j.Plan != nil {
		basis = m.planBasis(j)
	}
	return view(j, now, basis)
}

// planGen orders the dry runs of a job among themselves and against its
// runs; kept in memory only, as no dry run outlives the backend.
type planGen struct {
	runs    uint64 // runs started
	started uint64 // dry runs started
	stored  uint64 // the dry run whose plan is saved
}

// dryRunTicket is what a dry run saw of its job when it started.
type dryRunTicket struct {
	seq, runs uint64
	basis     string
}

func (m *Manager) genLocked(id string) *planGen {
	g, ok := m.gens[id]
	if !ok {
		g = &planGen{}
		m.gens[id] = g
	}
	return g
}

// startDryRun takes a copy of the job to compute the plan of, and its
// ticket; a queued or running job has none.
func (m *Manager) startDryRun(id string) (Job, dryRunTicket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, err := m.find(id)
	if err != nil {
		return Job{}, dryRunTicket{}, err
	}
	if m.runner.Active(id) {
		return Job{}, dryRunTicket{}, conflict(DetailActive, "the job is running")
	}
	g := m.genLocked(id)
	g.started++
	return clone(j), dryRunTicket{seq: g.started, runs: g.runs, basis: m.planBasis(j)}, nil
}

// storePlan saves the plan of a dry run unless it no longer describes the
// job: the job or its connections changed, a run started, or a dry run
// started later has already saved its plan.
func (m *Manager) storePlan(id string, t dryRunTicket, sum *PlanSummary) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, err := m.find(id)
	if err != nil {
		return err
	}
	g := m.genLocked(id)
	switch {
	case g.stored > t.seq:
		return conflict(DetailDryRunStale, "a later dry run of the job ended first")
	case g.runs != t.runs:
		return conflict(DetailDryRunStale, "the job ran during the dry run; run it again")
	case m.planBasis(j) != t.basis:
		return conflict(DetailDryRunStale,
			"the job or its connections changed during the dry run; run it again")
	}
	g.stored = t.seq
	if sum != nil {
		stored := *sum
		stored.Basis = t.basis
		j.Plan = &stored
	} else {
		j.Plan = nil
	}
	m.persistLocked()
	m.watchPlanLocked(j)
	return nil
}

// ConnectionChanged sends a job.event for each job with a plan and a side on
// the connection: its edit or removal may have outdated the plan (canRun).
func (m *Manager) ConnectionChanged(connID string) {
	m.mu.Lock()
	now := time.Now()
	var out []Job
	for _, j := range m.jobs {
		if j.Plan != nil && (j.Source.ConnID == connID || j.Dest.ConnID == connID) {
			out = append(out, m.viewLocked(j, now))
		}
	}
	m.mu.Unlock()
	for _, j := range out {
		m.emitJob(j)
	}
}
