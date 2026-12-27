package app

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"octobucket/backend/internal/catalog"
	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

type idParams struct {
	ID string `json:"id"`
}

func (p *idParams) Validate() error { return required("id", p.ID) }

type updateParams struct {
	conn.Input

	ID string `json:"id"`
}

type testParams struct {
	// ID of a saved connection; with Draft, a secret Draft does not send is
	// the stored one.
	ID    string      `json:"id,omitempty"`
	Draft *conn.Input `json:"draft,omitempty"`
}

type resolveParams struct {
	// ID of the saved connection being edited: secrets not sent are stored.
	ID    string     `json:"id,omitempty"`
	Draft conn.Input `json:"draft"`
}

type connParams struct {
	ConnID string `json:"connectionId"`
}

func (p *connParams) Validate() error { return required("connectionId", p.ConnID) }

type providerParams struct {
	Provider string `json:"provider"`
}

type profileParams struct {
	ConnID string `json:"connectionId"`
	Bucket string `json:"bucket,omitempty"`
	// Fresh probes the bucket again instead of answering from the cache.
	Fresh bool `json:"fresh,omitempty"`
}

func (p *profileParams) Validate() error { return required("connectionId", p.ConnID) }

type connectionView struct {
	conn.Connection

	Summary string `json:"summary"`
}

// connectionDetail is the result of connection.get: the connection and which
// of its listed secrets the keyring has lost.
type connectionDetail struct {
	connectionView

	SecretsMissing []string `json:"secretsMissing,omitempty"`
}

type connectionList struct {
	Items []connectionView `json:"items"`
	// LegacyIgnored reports that connections of an earlier version were set
	// aside and none were added since (see conn.Manager.LegacyIgnored).
	LegacyIgnored bool `json:"legacyIgnored,omitempty"`
}

type fieldError struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
	// Params are the values the text of the reason shows.
	Params map[string]any `json:"params,omitempty"`
}

type resolveResult struct {
	Settings    any          `json:"settings"`
	FieldErrors []fieldError `json:"fieldErrors"`
	// Derived lists the derived fields of the form whose value in the draft
	// is empty or the one the backend derives: a client shows them as
	// derived (a saved connection: until the user enters a value).
	Derived []string `json:"derived"`
	// Testable: connection.test takes the draft (the problems are only
	// of what saving needs, such as the name).
	Testable bool `json:"testable"`
	// Warnings of the normalized settings; saving needs those with needsAck
	// in the draft's acknowledged.
	Warnings []source.Warning `json:"warnings"`
}

type testResult struct {
	BucketCount *int     `json:"bucketCount,omitempty"`
	LatencyMS   int64    `json:"latencyMs"`
	Summary     string   `json:"summary"`
	Warnings    []string `json:"warnings"`
	// Profile is the provider matrix checked against the server.
	Profile profile `json:"profile"`
}

var (
	_ rpc.Validator = (*profileParams)(nil)
	_ rpc.Validator = (*connParams)(nil)
	_ rpc.Validator = (*idParams)(nil)
)

func (a *App) registerConnections(debug bool) {
	s := a.srv

	s.Handle("provider.list", rpc.Typed(a.listProviders))
	s.Handle("provider.profile", rpc.Typed(a.providerProfile))
	s.Handle("provider.resolve", rpc.Typed(a.resolveProvider))

	s.Handle("connection.list", rpc.Typed(a.listConnections))
	s.Handle("connection.get", rpc.Typed(a.getConnection))
	s.Handle("connection.create", rpc.Typed(a.createConnection))
	s.Handle("connection.update", rpc.Typed(a.updateConnection))
	s.Handle("connection.delete", rpc.Typed(a.deleteConnection))
	s.Handle("connection.keyedObjects", rpc.Typed(a.connectionKeyedObjects))
	s.Handle("connection.test", rpc.Typed(a.testConnection))
	s.Handle("connection.profile", rpc.Typed(a.connectionProfile))

	if debug && a.memory != nil {
		s.Handle("debug.keyringDump", rpc.Typed(a.keyringDump))
	}
}

func (a *App) listProviders(context.Context, rpc.Empty) (items[source.Descriptor], error) {
	return newItems(a.providers.Descriptors()), nil
}

// resolveProvider normalizes a draft without saving it and without a
// request to the storage, so clients can show derived settings and problems
// while the user types. Secret values are only checked for presence.
func (a *App) resolveProvider(_ context.Context, p resolveParams) (resolveResult, error) {
	mode := source.SecretRequired
	if p.ID != "" {
		mode = source.SecretOptional
	}
	in := p.Draft
	in.Secrets = maps.Clone(p.Draft.Secrets)
	err := a.conns.Resolve(&in, mode)
	problems, ok := conn.FieldErrors(err)
	if !ok {
		return resolveResult{}, err
	}
	res := resolveResult{Settings: struct{}{}, FieldErrors: []fieldError{}, Derived: []string{},
		Testable: !blocksTest(problems), Warnings: []source.Warning{}}
	if len(in.Settings) > 0 {
		res.Settings = in.Settings
	}
	if pr, ok := a.providers.Provider(in.Provider); ok && len(in.Settings) > 0 {
		res.Warnings = append(res.Warnings, a.providers.Warnings(pr, in.Settings)...)
	}
	for _, e := range problems {
		res.FieldErrors = append(res.FieldErrors, fieldError{
			Field: e.Data.Field, Reason: e.Data.Detail, Params: e.Data.Params,
		})
	}
	if d, ok := a.providers.Descriptor(p.Draft.Provider); ok {
		for _, f := range d.Form {
			if f.Derived != nil && a.isDerived(p.Draft, mode, f.ID, in.Settings) {
				res.Derived = append(res.Derived, f.ID)
			}
		}
	}
	return res, nil
}

// blocksTest reports whether a draft with these problems cannot be tested:
// a test needs everything but the name.
func blocksTest(problems []*rpc.Error) bool {
	return slices.ContainsFunc(problems, func(e *rpc.Error) bool {
		return e.Data.Detail != conn.ProblemNameRequired
	})
}

// isDerived reports whether the field id of the normalized settings holds
// what the provider derives when the draft leaves the field empty.
func (a *App) isDerived(d conn.Input, mode source.SecretMode, id string, normalized json.RawMessage) bool {
	got, ok := settingAt(normalized, id)
	if !ok {
		return false
	}
	emptied, err := withSetting(d.Settings, id, "")
	if err != nil {
		return false
	}
	d.Settings = emptied
	d.Secrets = maps.Clone(d.Secrets)
	if err := a.conns.Resolve(&d, mode); err != nil {
		if _, ok := conn.FieldErrors(err); !ok {
			return false
		}
	}
	derived, ok := settingAt(d.Settings, id)
	return ok && derived == got
}

// settingAt is the value at a field id of a form ("a.b": b of the object
// a) in settings.
func settingAt(settings json.RawMessage, id string) (any, bool) {
	var v any
	if json.Unmarshal(settings, &v) != nil {
		return nil, false
	}
	for _, key := range strings.Split(id, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = m[key]; !ok {
			return nil, false
		}
	}
	return v, true
}

// withSetting returns settings with the field id set to v.
func withSetting(settings json.RawMessage, id string, v any) (json.RawMessage, error) {
	root := map[string]any{}
	if len(settings) > 0 && string(settings) != "null" {
		if err := json.Unmarshal(settings, &root); err != nil {
			return nil, err
		}
	}
	keys := strings.Split(id, ".")
	m := root
	for _, key := range keys[:len(keys)-1] {
		next, ok := m[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[key] = next
		}
		m = next
	}
	m[keys[len(keys)-1]] = v
	return json.Marshal(root)
}

func (a *App) view(c conn.Connection) connectionView {
	return connectionView{Connection: c, Summary: a.conns.Summary(c)}
}

func (a *App) listConnections(context.Context, rpc.Empty) (connectionList, error) {
	list := a.conns.List()
	views := make([]connectionView, 0, len(list))
	for _, c := range list {
		views = append(views, a.view(c))
	}
	return connectionList{Items: views, LegacyIgnored: a.conns.LegacyIgnored()}, nil
}

func (a *App) getConnection(ctx context.Context, p idParams) (connectionDetail, error) {
	c, err := a.conns.Get(p.ID)
	if err != nil {
		return connectionDetail{}, err
	}
	d := connectionDetail{connectionView: a.view(c)}
	if d.SecretsMissing, err = a.conns.MissingSecrets(ctx, p.ID); err != nil {
		// The editor must still open; only missing secrets are reported.
		a.log.Warn("cannot read connection secrets", "id", p.ID, "err", err)
	}
	return d, nil
}

func (a *App) createConnection(ctx context.Context, in conn.Input) (connectionView, error) {
	c, err := a.conns.Create(ctx, in)
	if err != nil {
		return connectionView{}, err
	}
	return a.view(c), nil
}

func (a *App) updateConnection(ctx context.Context, p updateParams) (connectionView, error) {
	if p.ID == "" {
		return connectionView{}, rpc.InvalidParamsf("id is required")
	}
	a.forgetProfiles(p.ID)
	c, err := a.conns.Update(ctx, p.ID, p.Input)
	if err != nil {
		return connectionView{}, err
	}
	a.jobsOfConnectionChanged(p.ID)
	return a.view(c), nil
}

func (a *App) deleteConnection(ctx context.Context, p idParams) (rpc.Empty, error) {
	c, err := a.conns.Get(p.ID)
	if err != nil {
		return rpc.Empty{}, err
	}
	removed := catalog.RemovedConn{Name: c.Name, Where: a.conns.Summary(c)}
	a.forgetProfiles(p.ID)
	// A connection removed with its secrets left in the keyring is gone all
	// the same: what is kept of it elsewhere goes too, and the error says
	// what was left.
	removeErr := a.conns.Delete(ctx, p.ID)
	if removeErr != nil && rpc.AsError(removeErr).Data.Detail != conn.DetailSecretsLeft {
		return rpc.Empty{}, removeErr
	}
	a.jobsOfConnectionChanged(p.ID)
	if err := a.catalog.ForgetConnection(ctx, p.ID, removed); err != nil {
		a.log.Warn("cannot clean the catalog", "err", err)
	}
	if err := a.keys.ForgetConnection(p.ID); err != nil {
		// Repaired on the next start or key.delete (forgetRemovedDefaults).
		a.log.Warn("cannot drop the key defaults of the removed connection", "err", err)
	}
	return rpc.Empty{}, removeErr
}

// forgetRemovedDefaults drops key defaults of connections that no longer
// exist: such a default would keep its key from being deleted, out of the
// user's sight.
func (a *App) forgetRemovedDefaults() error {
	return a.keys.ForgetConnectionsExcept(func(connID string) bool {
		_, err := a.conns.Get(connID)
		return err == nil
	})
}

// connectionKeyedObjects is what the removal of a connection leaves behind
// of its objects known to be encrypted with saved keys: the keys keep them
// (key.list, places), so the user knows not to delete those keys.
type connectionKeyedObjects struct {
	Objects int        `json:"objects"`
	Keys    []keyCount `json:"keys"`
}

type keyCount struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Objects int    `json:"objects"`
}

func (a *App) connectionKeyedObjects(ctx context.Context, p idParams) (connectionKeyedObjects, error) {
	out := connectionKeyedObjects{Keys: []keyCount{}}
	if _, err := a.conns.Get(p.ID); err != nil {
		return out, err
	}
	places, _, err := a.keyPlaces(ctx)
	if err != nil {
		return out, err
	}
	for _, k := range a.keys.List() {
		in := slices.DeleteFunc(slices.Clone(places[k.ID]), func(pl keyPlace) bool {
			return pl.Removed || pl.ConnID != p.ID
		})
		if len(in) == 0 {
			continue
		}
		c := keyCount{ID: k.ID, Name: k.Name}
		for _, pl := range in {
			c.Objects += pl.Objects
		}
		out.Objects += c.Objects
		out.Keys = append(out.Keys, c)
	}
	return out, nil
}

// jobsOfConnectionChanged lets clients see the plans the edit or removal of
// a connection outdated.
func (a *App) jobsOfConnectionChanged(id string) {
	if a.jobs != nil {
		a.jobs.ConnectionChanged(id)
	}
}

func (a *App) testConnection(ctx context.Context, p testParams) (testResult, error) {
	var t source.Target
	switch {
	case p.Draft != nil:
		var err error
		if t, err = a.draftTarget(ctx, p); err != nil {
			return testResult{}, err
		}
	case p.ID != "":
		var err error
		if t, err = a.conns.Target(ctx, p.ID); err != nil {
			return testResult{}, err
		}
	default:
		return testResult{}, rpc.InvalidParamsf("id or draft is required")
	}

	rt, ok := a.providers.Runtime(t.Provider.Kind())
	if !ok {
		return testResult{}, rpc.Errorf(rpc.KindNotImplemented,
			"connections of kind %s cannot be tested", t.Provider.Kind())
	}
	r, err := rt.Test(ctx, t)
	if err != nil {
		return testResult{}, err
	}
	k, _ := a.providers.Kind(t.Provider.Kind())
	warnings := slices.Clone(r.Warnings)
	if warnings == nil {
		warnings = []string{}
	}
	for _, w := range a.providers.Warnings(t.Provider, t.Settings) {
		if !slices.Contains(warnings, w.Code) {
			warnings = append(warnings, w.Code)
		}
	}
	return testResult{
		BucketCount: r.BucketCount,
		LatencyMS:   r.Latency.Milliseconds(),
		Summary:     k.Summary(t.Provider, t.Settings),
		Warnings:    warnings,
		Profile:     a.newProfile(t.Provider, r.Features),
	}, nil
}

func (a *App) draftTarget(ctx context.Context, p testParams) (source.Target, error) {
	in := *p.Draft
	mode := source.SecretOptional
	if p.ID == "" {
		mode = source.SecretRequired
	}
	if err := a.conns.Normalize(&in, mode); err != nil {
		problems, ok := conn.FieldErrors(err)
		if !ok {
			return source.Target{}, err
		}
		// A test needs no name: the first problem of what it needs.
		for _, e := range problems {
			if blocksTest([]*rpc.Error{e}) {
				return source.Target{}, e
			}
		}
	}
	var stored map[string]creds.Secret
	if p.ID != "" {
		var err error
		if stored, err = a.conns.Secrets(ctx, p.ID); err != nil {
			return source.Target{}, err
		}
	}
	pr, _ := a.providers.Provider(in.Provider)
	t := source.Target{Name: in.Name, Provider: pr, Settings: in.Settings,
		Secrets: conn.DraftSecrets(stored, in.Secrets)}
	// A draft is never stored, so the store cannot tell the redactor.
	for _, sec := range t.Secrets {
		a.redactor.Add(sec)
	}
	return t, nil
}

func (a *App) keyringDump(context.Context, rpc.Empty) (map[string]string, error) {
	return a.memory.Dump(), nil
}
