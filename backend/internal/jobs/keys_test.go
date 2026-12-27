package jobs

import (
	"context"
	"encoding/base64"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// keylessRuntime is a runtime whose jobs cannot use customer keys.
type keylessRuntime struct {
	fakeRuntime
}

func (keylessRuntime) CheckRemoteKey(field string) error {
	return rpc.Problemf(field, "keysRefused", "jobs cannot use customer keys")
}

// Where jobs cannot use keys at all, a destination whose bucket has a key
// is refused for that reason, not as a key left to choose.
func TestValidateKeysWhereJobsHaveNone(t *testing.T) {
	providers := builtin.Registry()
	if err := providers.SetRuntime(s3kind.KindID, keylessRuntime{}); err != nil {
		t.Fatalf("SetRuntime(s3): %v", err)
	}
	m, cm := newManagerWith(t, providers)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	keyID, _ := importKey(t, m, "k", 1)
	if err := m.keys.SetDefault(keys.Default{ConnID: a, Bucket: "enc", KeyID: keyID}); err != nil {
		t.Fatalf("keys.SetDefault(): %v", err)
	}
	local := Endpoint{Type: EndpointLocal, Path: t.TempDir()}
	bucket := func(name, key string) Endpoint {
		return Endpoint{Type: EndpointConnection, ConnID: a, Bucket: name, KeyID: key}
	}
	tests := []struct {
		name string
		give Input
		want string
	}{
		{"bucket key not chosen", Input{Name: "n", Mode: rclone.ModeCopy, Source: local,
			Dest: bucket("enc", "")}, "dest/keysRefused"},
		{"key chosen", Input{Name: "n", Mode: rclone.ModeCopy, Source: local,
			Dest: bucket("dst", keyID)}, "dest/keysRefused"},
		{"no key anywhere", Input{Name: "n", Mode: rclone.ModeCopy, Source: local,
			Dest: bucket("dst", "")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := problem(validateNew(t.Context(), m, tt.give)); got != tt.want {
				t.Errorf("Validate() problem = %q, want %q", got, tt.want)
			}
		})
	}
}

// importKey saves a key whose 32 bytes are all b.
func importKey(t *testing.T, m *Manager, name string, b byte) (id, b64 string) {
	t.Helper()
	b64 = base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune(b)), 32)))
	k, err := m.keys.Import(t.Context(), name, creds.NewSecret(b64))
	if err != nil {
		t.Fatalf("keys.Import(%q): %v", name, err)
	}
	return k.ID, b64
}

func TestValidateKeys(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	keyID, _ := importKey(t, m, "k", 1)
	if err := m.keys.SetDefault(keys.Default{ConnID: a, Bucket: "enc", KeyID: keyID}); err != nil {
		t.Fatalf("keys.SetDefault(): %v", err)
	}
	local := Endpoint{Type: EndpointLocal, Path: t.TempDir()}
	bucket := func(name, key string) Endpoint {
		return Endpoint{Type: EndpointConnection, ConnID: a, Bucket: name, KeyID: key}
	}
	tests := []struct {
		name string
		give Input
		want string
	}{
		{"keys on both sides", Input{Name: "n", Mode: rclone.ModeCopy,
			Source: bucket("src", keyID), Dest: bucket("enc", keyID)}, ""},
		{"unknown key", Input{Name: "n", Mode: rclone.ModeCopy, Source: local,
			Dest: bucket("dst", "gone")}, "dest/" + ProblemKeyNotFound},
		{"key on a folder", Input{Name: "n", Mode: rclone.ModeCopy,
			Source: Endpoint{Type: EndpointLocal, Path: t.TempDir(), KeyID: keyID},
			Dest:   bucket("dst", "")},
			"source/" + ProblemKeyUnsupported},
		{"bucket key not chosen", Input{Name: "n", Mode: rclone.ModeCopy,
			Source: local, Dest: bucket("enc", "")}, "dest/" + ProblemDestKeyRequired},
		{"bucket key on the source side", Input{Name: "n", Mode: rclone.ModeCopy,
			Source: bucket("enc", ""), Dest: local}, ""},
		{"checksum with a key", Input{Name: "n", Mode: rclone.ModeCopy,
			Source: bucket("src", keyID), Dest: local,
			Options: rclone.Options{Transfers: 1, Checksum: true}},
			"checksum/" + ProblemChecksumWithKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := problem(validateNew(t.Context(), m, tt.give)); got != tt.want {
				t.Errorf("Validate() problem = %q, want %q", got, tt.want)
			}
		})
	}
	j, err := m.Create(t.Context(), tests[0].give)
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	if j.Source.KeyID != keyID || j.Dest.KeyID != keyID {
		t.Errorf("Create() key IDs = %q, %q, want %q on both sides",
			j.Source.KeyID, j.Dest.KeyID, keyID)
	}
	err = m.CheckKeyUnused(keyID)
	if err == nil {
		t.Fatalf("CheckKeyUnused(%q) = nil, want detail %s", keyID, DetailKeyInUse)
	}
	if got := rpc.AsError(err).Data.Detail; got != DetailKeyInUse {
		t.Errorf("CheckKeyUnused(%q) detail = %q, want %q", keyID, got, DetailKeyInUse)
	}
}

// Each side gets its own key, only through the environment, and never in
// what rclone reports.
func TestPrepareGivesEachSideItsKey(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	idA, keyA := importKey(t, m, "A", 1)
	idB, keyB := importKey(t, m, "B", 2)
	j := Job{ID: "j", Name: "j", Mode: rclone.ModeCopy,
		Source: Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "src", KeyID: idA},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "dst", KeyID: idB}}
	p, err := m.prepare(t.Context(), j)
	if err != nil {
		t.Fatalf("prepare(): %v", err)
	}
	defer p.clean()
	for _, want := range []string{"RCLONE_CONFIG_SRC_KEY=" + keyA, "RCLONE_CONFIG_DST_KEY=" + keyB} {
		if !slices.Contains(p.spec.Env, want) {
			t.Errorf("prepare().spec.Env = %q, want it to contain %q", p.spec.Env, want)
		}
	}
	args, _ := p.spec.Args()
	if line := strings.Join(args, " "); strings.Contains(line, keyA) || strings.Contains(line, keyB) {
		t.Errorf("Args() = %q, want no key on the command line", line)
	}
	raw := "bad key " + keyA + " / " + keyB
	if got := p.scrubText(raw); strings.Contains(got, keyA) || strings.Contains(got, keyB) {
		t.Errorf("scrubText(%q) = %q, want the keys removed", raw, got)
	}
}

func TestKeyConflict(t *testing.T) {
	m, cm := newManager(t)
	keyless := keylessManager(t)
	job := func(m *Manager, cm *conn.Manager) Job {
		a := addConn(t, cm, "a", "http://127.0.0.1:19000")
		return Job{
			Source: Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "src"},
			Dest:   Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "dst"},
		}
	}
	jobs := map[*Manager]Job{m: job(m, cm), keyless.m: job(keyless.m, keyless.cm)}
	tests := []struct {
		name        string
		giveChecks  []KeyCheck
		giveKeyless bool
		want        string
	}{
		{
			name:       "all readable",
			giveChecks: []KeyCheck{{Side: SideSource, Checked: 3}, {Side: SideDest, Checked: 2}},
		},
		{
			name:       "source under another key",
			giveChecks: []KeyCheck{{Side: SideSource, Checked: 3, OtherKey: 1}},
			want:       DetailSourceKeys,
		},
		{
			name:       "source needs a key",
			giveChecks: []KeyCheck{{Side: SideSource, Checked: 3, NeedKey: 1}},
			want:       DetailSourceKeys,
		},
		{
			name:       "destination encrypted, job writes plain",
			giveChecks: []KeyCheck{{Side: SideDest, Checked: 3, NeedKey: 1}},
			want:       DetailDestEncrypted,
		},
		{
			name:       "destination under another key",
			giveChecks: []KeyCheck{{Side: SideDest, Checked: 3, OtherKey: 2}},
			want:       DetailDestKeys,
		},
		{
			name:        "source needs a key jobs cannot use",
			giveChecks:  []KeyCheck{{Side: SideSource, Checked: 3, NeedKey: 1}},
			giveKeyless: true,
			want:        ProblemKeyObjects,
		},
		{
			name:        "destination encrypted, jobs cannot use keys",
			giveChecks:  []KeyCheck{{Side: SideDest, Checked: 3, NeedKey: 2}},
			giveKeyless: true,
			want:        ProblemKeyObjects,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mgr := m
			if tt.giveKeyless {
				mgr = keyless.m
			}
			err := mgr.keyConflict(jobs[mgr], tt.giveChecks)
			got := ""
			if err != nil {
				got = rpc.AsError(err).Data.Detail
			}
			if got != tt.want {
				t.Errorf("keyConflict(%+v) detail = %q, want %q", tt.giveChecks, got, tt.want)
			}
		})
	}
}

type managerWithConns struct {
	m  *Manager
	cm *conn.Manager
}

// keylessManager is a manager whose S3 jobs cannot use customer keys.
func keylessManager(t *testing.T) managerWithConns {
	t.Helper()
	providers := builtin.Registry()
	if err := providers.SetRuntime(s3kind.KindID, keylessRuntime{}); err != nil {
		t.Fatalf("SetRuntime(s3): %v", err)
	}
	m, cm := newManagerWith(t, providers)
	return managerWithConns{m: m, cm: cm}
}

// fakeReader serves bucket listings and answers HEADs by the key an object
// was "written" with (0 = plain); remembered is what its catalog knows.
type fakeReader struct {
	objects    map[string]byte // bucket/key → key byte
	remembered []string        // bucket/key of objects known to be under a customer key
	// writes answers CheckWrites by bucket (nil: writes are allowed).
	writes map[string]error
}

func (r fakeReader) CheckWrites(_ context.Context, _, bucket string) error {
	return r.writes[bucket]
}

func (r fakeReader) KnownCustomerKey(
	_ context.Context, _, bucket, prefix string, _, examples int,
) (Remembered, error) {
	var out Remembered
	for _, k := range r.remembered {
		if key, ok := strings.CutPrefix(k, bucket+"/"); ok && strings.HasPrefix(key, prefix) {
			out.Count++
			if len(out.Examples) < examples {
				out.Examples = append(out.Examples, key)
			}
		}
	}
	return out, nil
}

func (r fakeReader) Sample(
	_ context.Context, _, bucket, prefix string, n int, match rclone.MatchFunc,
) ([]string, error) {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(r.objects)) {
		rest, ok := strings.CutPrefix(k, bucket+"/"+prefix)
		if ok && len(out) < n && (match == nil || match(rest, 1, time.Time{})) {
			out = append(out, prefix+rest)
		}
	}
	return out, nil
}

func (r fakeReader) Read(
	_ context.Context, _, bucket, key string, ck *source.CustomerKey,
) error {
	b, ok := r.objects[bucket+"/"+key]
	switch {
	case !ok:
		return rpc.Errorf(rpc.KindNotFound, "no object")
	case b == 0 && ck == nil:
		return nil
	case ck == nil:
		return rpc.Errorf(rpc.KindKeyRequired, "needs a key")
	case b == 0:
		return rpc.Errorf(rpc.KindKeyMismatch, "not encrypted with a customer key")
	}
	want, _ := source.NewCustomerKey([]byte(strings.Repeat(string(rune(b)), 32)))
	if *ck != want {
		return rpc.Errorf(rpc.KindKeyMismatch, "key does not match")
	}
	return nil
}

func (fakeReader) DeletesRecoverable(context.Context, string, string) (bool, error) {
	return false, nil
}

// writingRunner "writes" its files with the key it is told (or a wrong one)
// and reports them as rclone does.
type writingRunner struct {
	reader  fakeReader
	files   []string
	keyByte byte
}

func (r writingRunner) DryRun(context.Context, rclone.Spec) (rclone.Plan, error) {
	return rclone.Plan{Add: len(r.files)}, nil
}

func (r writingRunner) Run(
	_ context.Context, s rclone.Spec, _ func(rclone.Stats), _ func(int),
) (rclone.Result, error) {
	for _, f := range r.files {
		r.reader.objects["dst/out/"+f] = r.keyByte
		s.Written(f)
	}
	return rclone.Result{}, nil
}

func TestRunChecksKeysAndReadsBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm := newManager(t)
		a := addConn(t, cm, "a", "http://127.0.0.1:19000")
		idA, _ := importKey(t, m, "A", 1)
		idB, _ := importKey(t, m, "B", 2)
		reader := fakeReader{objects: map[string]byte{
			"src/one": 1, "src/two": 1, "dst/out/old": 1,
		}}
		m.store = reader
		type wrote struct{ key, keyID string }
		var got []wrote
		m.written = func(_ context.Context, _, bucket, key, keyID string) {
			got = append(got, wrote{key: bucket + "/" + key, keyID: keyID})
		}
		run := func(r writingRunner, o rclone.Options) Job {
			t.Helper()
			m.findRunner = func(context.Context) (runner, error) { return r, nil }
			j, err := m.Create(t.Context(), Input{Name: "j", Mode: rclone.ModeCopy, Options: o,
				Source: Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "src", KeyID: idA},
				Dest: Endpoint{
					Type: EndpointConnection, ConnID: a, Bucket: "dst", Prefix: "out", KeyID: idB,
				}})
			if err != nil {
				t.Fatalf("Create(): %v", err)
			}
			if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
				t.Fatalf("Run(%q): %v", j.ID, err)
			}
			synctest.Wait()
			j, _ = m.Get(j.ID)
			return j
		}

		// dst/out/old is under key A: writing with B would mix the keys
		j := run(writingRunner{reader: reader, files: []string{"one"}, keyByte: 2},
			rclone.Options{Transfers: 1})
		if j.Run.State != StateFailed || j.Run.Detail != DetailDestKeys || len(got) != 0 {
			t.Fatalf("run into a destination under another key = %+v, wrote %v; "+
				"want state %s with detail %s, nothing written",
				j.Run, got, StateFailed, DetailDestKeys)
		}
		p, err := m.DryRun(t.Context(), j.ID)
		if err != nil {
			t.Fatalf("DryRun(%q): %v", j.ID, err)
		}
		if len(p.KeyChecks) != 2 || p.KeyChecks[1].OtherKey != 1 ||
			!slices.Equal(p.KeyChecks[1].Examples, []string{"out/old"}) {
			t.Errorf("DryRun(%q).KeyChecks = %+v, "+
				"want 2 with the dest one under another key at out/old", j.ID, p.KeyChecks)
		}

		delete(reader.objects, "dst/out/old")
		j = run(writingRunner{reader: reader, files: []string{"one", "two"}, keyByte: 2},
			rclone.Options{Transfers: 1})
		if j.Run.State != StateDone || j.Run.Verify == nil || j.Run.Verify.Checked != 2 ||
			j.Run.Verify.FailedCount != 0 || j.Run.Verify.KeyID != idB {
			t.Fatalf("run into a clean destination = %+v %+v, want state %s, 2 checked, none failed under key %q",
				j.Run, j.Run.Verify, StateDone, idB)
		}
		want := []wrote{{key: "dst/out/one", keyID: idB}, {key: "dst/out/two", keyID: idB}}
		if diff := cmp.Diff(want, got, cmp.AllowUnexported(wrote{})); diff != "" {
			t.Errorf("written mismatch (-want +got):\n%s", diff)
		}

		// the "storage" ignored the key: the read-back fails the run
		j = run(writingRunner{reader: reader, files: []string{"one"}, keyByte: 3},
			rclone.Options{Transfers: 1})
		if j.Run.State != StateFailed || j.Run.Detail != DetailVerifyFailed ||
			!slices.Equal(j.Run.Verify.Failed, []string{"one"}) {
			t.Fatalf("bad write run = %+v %+v, want state %s with detail %s, failed [one]",
				j.Run, j.Run.Verify, StateFailed, DetailVerifyFailed)
		}

		// a source object under another key stops the run before rclone
		reader.objects["src/three"] = 3
		j = run(writingRunner{reader: reader, files: []string{"one"}, keyByte: 2},
			rclone.Options{Transfers: 1})
		if j.Run.State != StateFailed || j.Run.Detail != DetailSourceKeys {
			t.Fatalf("mixed source run = %+v, want state %s with detail %s",
				j.Run, StateFailed, DetailSourceKeys)
		}
		m.Shutdown()
	})
}

// The source is sampled through the job's filters, the destination whole.
func TestKeyChecksFollowSourceFilters(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	idA, _ := importKey(t, m, "A", 1)
	m.store = fakeReader{objects: map[string]byte{
		"src/p/a.jpg": 1, "src/p/b.tmp": 2, "dst/a.jpg": 1, "dst/b.tmp": 2,
	}}
	j := Job{
		Mode:    rclone.ModeCopy,
		Source:  Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "src", Prefix: "p/", KeyID: idA},
		Dest:    Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "dst", KeyID: idA},
		Filters: rclone.Filters{Exclude: []string{"*.tmp"}},
	}
	checks, err := m.checkKeys(t.Context(), j)
	if err != nil {
		t.Fatalf("checkKeys(): %v", err)
	}
	want := []KeyCheck{
		{Side: SideSource, KeyID: idA, Checked: 1, Examples: []string{}},
		{Side: SideDest, KeyID: idA, Checked: 2, OtherKey: 1, Examples: []string{"b.tmp"}},
	}
	if diff := cmp.Diff(want, checks); diff != "" {
		t.Errorf("checkKeys() mismatch (-want +got):\n%s", diff)
	}
}

func TestSavedJobRechecksRequiredDestinationKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm := newManager(t)
		defer m.Shutdown()
		a := addConn(t, cm, "a", "https://example.test")
		reader := fakeReader{objects: map[string]byte{}}
		m.store = reader
		m.findRunner = func(context.Context) (runner, error) {
			return writingRunner{reader: reader, files: []string{"should-not-exist"}}, nil
		}
		j, err := m.Create(t.Context(), Input{Name: "before encryption", Mode: rclone.ModeCopy,
			Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
			Dest:   Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "dst"}})
		if err != nil {
			t.Fatal(err)
		}
		id, _ := importKey(t, m, "required", 1)
		if err := m.keys.SetDefault(keys.Default{ConnID: a, Bucket: "dst", KeyID: id}); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		finished, err := m.Get(j.ID)
		if err != nil || finished.Run.State != StateFailed || finished.Run.Detail != ProblemDestKeyRequired || len(reader.objects) != 0 {
			t.Fatalf("run=%+v, objects=%v, err=%v", finished.Run, reader.objects, err)
		}
	})
}

// A bucket whose default key was cleared, or that never had one, still
// refuses a job without a key when the catalog remembers objects under a
// customer key below the side's path.
func TestValidateRefusesRememberedCustomerKeys(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	m.store = fakeReader{objects: map[string]byte{}, remembered: []string{"enc/out/old"}}
	local := Endpoint{Type: EndpointLocal, Path: t.TempDir()}
	bucket := func(name, prefix string) Endpoint {
		return Endpoint{Type: EndpointConnection, ConnID: a, Bucket: name, Prefix: prefix}
	}
	tests := []struct {
		name string
		give Input
		want string
	}{
		{"into the bucket", Input{Name: "n", Mode: rclone.ModeSync,
			Source: local, Dest: bucket("enc", "")}, "dest/" + DetailDestEncrypted},
		{"into the folder", Input{Name: "n", Mode: rclone.ModeCopy,
			Source: local, Dest: bucket("enc", "out")}, "dest/" + DetailDestEncrypted},
		{"into another folder", Input{Name: "n", Mode: rclone.ModeCopy,
			Source: local, Dest: bucket("enc", "plain")}, ""},
		{"plain bucket", Input{Name: "n", Mode: rclone.ModeSync,
			Source: local, Dest: bucket("plain", "")}, ""},
		{"out of the bucket", Input{Name: "n", Mode: rclone.ModeMove,
			Source: bucket("enc", "out"), Dest: local}, "source/" + DetailSourceKeys},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := problem(validateNew(t.Context(), m, tt.give)); got != tt.want {
				t.Errorf("Validate() problem = %q, want %q", got, tt.want)
			}
		})
	}
}

// Where jobs cannot use customer keys at all, remembered objects under a
// customer key refuse a side with a code that does not ask for a key, and
// with what the user needs to find them.
func TestValidateRememberedKeysWhereJobsHaveNone(t *testing.T) {
	km := keylessManager(t)
	a := addConn(t, km.cm, "a", "http://127.0.0.1:19000")
	km.m.store = fakeReader{objects: map[string]byte{},
		remembered: []string{"enc/out/old", "enc/out/older"}}
	local := Endpoint{Type: EndpointLocal, Path: t.TempDir()}
	enc := Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "enc", Prefix: "out"}
	for _, tt := range []struct {
		name string
		give Input
		want string
	}{
		{"into", Input{Name: "n", Mode: rclone.ModeCopy, Source: local, Dest: enc},
			"dest/" + ProblemKeyObjects},
		{"out of", Input{Name: "n", Mode: rclone.ModeCopy, Source: enc, Dest: local},
			"source/" + ProblemKeyObjects},
	} {
		err := validateNew(t.Context(), km.m, tt.give)
		params := rpc.AsError(err).Data.Params
		if problem(err) != tt.want || params["count"] != 2 || params["example"] != "out/old" {
			t.Errorf("Validate(%s) = %v, params %v; want %s, count 2, example out/old",
				tt.name, err, params, tt.want)
		}
	}
}

// A job without keys is checked like a keyed one: what the catalog or the
// sample shows refuses the run before rclone writes anything, also after a
// dry run made while the bucket was still plain.
func TestRunWithoutKeysChecksBuckets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm := newManager(t)
		defer m.Shutdown()
		a := addConn(t, cm, "a", "http://127.0.0.1:19000")
		reader := fakeReader{objects: map[string]byte{"src/one": 0, "dst/out/old": 0}}
		m.store = reader
		r := writingRunner{reader: reader, files: []string{"one"}}
		m.findRunner = func(context.Context) (runner, error) { return r, nil }
		run := func(id string) Job {
			t.Helper()
			if _, err := m.Run(t.Context(), id, 0); err != nil {
				t.Fatalf("Run(%q): %v", id, err)
			}
			synctest.Wait()
			j, _ := m.Get(id)
			return j
		}
		refused := func(name, id, detail string, objects int) {
			t.Helper()
			if j := run(id); j.Run.State != StateFailed || j.Run.Detail != detail ||
				len(reader.objects) != objects {
				t.Fatalf("run %s = %+v, objects %v; want state %s with detail %s, nothing written",
					name, j.Run, reader.objects, StateFailed, detail)
			}
		}
		toDst, err := m.Create(t.Context(), Input{Name: "to dst", Mode: rclone.ModeSync,
			Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
			Dest:   Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "dst", Prefix: "out"}})
		if err != nil {
			t.Fatalf("Create(): %v", err)
		}
		p, err := m.DryRun(t.Context(), toDst.ID)
		if err != nil {
			t.Fatalf("DryRun(%q): %v", toDst.ID, err)
		}
		if len(p.KeyChecks) != 1 || p.KeyChecks[0].Checked != 1 || p.KeyChecks[0].problems() != 0 {
			t.Errorf("DryRun(%q).KeyChecks = %+v, want one plain dest check", toDst.ID, p.KeyChecks)
		}
		// encrypted since the dry run, with no default key set
		reader.objects["dst/out/old"] = 1
		refused("into a sampled encrypted destination", toDst.ID, DetailDestEncrypted, 2)

		fromSrc, err := m.Create(t.Context(), Input{Name: "from src", Mode: rclone.ModeCopy,
			Source: Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "src"},
			Dest:   Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "dst", Prefix: "out"}})
		if err != nil {
			t.Fatalf("Create(): %v", err)
		}
		reader.objects["dst/out/old"] = 0
		reader.objects["src/two"] = 1
		refused("from a sampled encrypted source", fromSrc.ID, DetailSourceKeys, 3)

		delete(reader.objects, "src/two")
		j := run(fromSrc.ID)
		if _, ok := reader.objects["dst/out/one"]; j.Run.State != StateDone || !ok {
			t.Fatalf("run between plain buckets = %+v, objects %v; want state %s, one written",
				j.Run, reader.objects, StateDone)
		}
		delete(reader.objects, "dst/out/one")

		// not in any sample; only the catalog knows
		m.store = fakeReader{objects: reader.objects, remembered: []string{"src/three"}}
		refused("from a remembered encrypted source", fromSrc.ID, DetailSourceKeys, 2)
		m.store = fakeReader{objects: reader.objects, remembered: []string{"dst/out/three"}}
		refused("into a remembered encrypted destination", fromSrc.ID, DetailDestEncrypted, 2)
		if _, err := m.DryRun(t.Context(), fromSrc.ID); problem(err) != "dest/"+DetailDestEncrypted {
			t.Errorf("DryRun(%q) problem = %q, want %q", fromSrc.ID, problem(err),
				"dest/"+DetailDestEncrypted)
		}
	})
}

// strictStore fails the test on any question: sides without buckets have
// no customer keys to look for.
type strictStore struct{ t *testing.T }

func (s strictStore) Sample(
	context.Context, string, string, string, int, rclone.MatchFunc,
) ([]string, error) {
	s.t.Error("Sample() called")
	return nil, nil
}

func (s strictStore) Read(context.Context, string, string, string, *source.CustomerKey) error {
	s.t.Error("Read() called")
	return nil
}

func (s strictStore) DeletesRecoverable(context.Context, string, string) (bool, error) {
	s.t.Error("DeletesRecoverable() called")
	return false, nil
}

func (s strictStore) CheckWrites(context.Context, string, string) error {
	s.t.Error("CheckWrites() called")
	return nil
}

func (s strictStore) KnownCustomerKey(
	context.Context, string, string, string, int, int,
) (Remembered, error) {
	s.t.Error("KnownCustomerKey() called")
	return Remembered{Count: 1}, nil
}

func TestSidesWithoutBucketsHaveNoKeyChecks(t *testing.T) {
	m, cm := newFilesManager(t)
	m.store = strictStore{t: t}
	ftp := Endpoint{Type: EndpointConnection, ConnID: addFTPConn(t, cm, "alice", "/pub")}
	local := Endpoint{Type: EndpointLocal, Path: t.TempDir()}
	for _, in := range []Input{
		{Name: "up", Mode: rclone.ModeSync, Source: local, Dest: ftp},
		{Name: "down", Mode: rclone.ModeMove, Source: ftp, Dest: local},
	} {
		if err := validateNew(t.Context(), m, in); err != nil {
			t.Errorf("Validate(%s) = %v, want nil", in.Name, err)
		}
		checks, err := m.checkKeys(t.Context(), Job{Mode: in.Mode, Source: in.Source, Dest: in.Dest})
		if err != nil || checks != nil {
			t.Errorf("checkKeys(%s) = %+v, %v; want none", in.Name, checks, err)
		}
	}
}
