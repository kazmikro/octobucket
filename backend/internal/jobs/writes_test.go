package jobs

import (
	"context"
	"testing"
	"testing/synctest"

	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// A bucket destination that refuses writes refuses a new job, and a saved
// one moved into it, when it is checked and saved, and again before a dry
// run or a run; a saved job keeps its destination editable and is only
// warned. A bucket that only is read from refuses nothing.
func TestDestinationThatRefusesWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm := newManager(t)
		defer m.Shutdown()
		a := addConn(t, cm, "a", "http://127.0.0.1:19000")
		reader := fakeReader{objects: map[string]byte{}}
		m.store = reader
		m.findRunner = func(context.Context) (runner, error) {
			return writingRunner{reader: reader, files: []string{"f"}}, nil
		}
		local := Endpoint{Type: EndpointLocal, Path: t.TempDir()}
		bucket := Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "dst"}
		in := Input{Name: "up", Mode: rclone.ModeCopy, Source: local, Dest: bucket}
		j, err := m.Create(t.Context(), in)
		if err != nil {
			t.Fatalf("Create() before the refusal: %v", err)
		}

		reader.writes = map[string]error{"dst": &source.WritesRefusedError{
			Err: rpc.Errorf(rpc.KindConflict, "emptied").WithDetail("emptying").
				WithParams(map[string]any{"since": "2026-11-19"}),
		}}
		m.store = reader
		const want = "dest/emptying"
		err = validateNew(t.Context(), m, in)
		if problem(err) != want || rpc.AsError(err).Data.Params["since"] != "2026-11-19" {
			t.Errorf("Validate() = %v, want %s with its params", err, want)
		}
		if _, err := m.Create(t.Context(), in); problem(err) != want {
			t.Errorf("Create() = %v, want %s", err, want)
		}
		renamed := in
		renamed.Name = "renamed"
		warning, err := m.Validate(t.Context(), j.ID, renamed)
		if err != nil || problem(warning) != want {
			t.Errorf("Validate(%s) = %v, %v; want warning %s", j.ID, warning, err, want)
		}
		if got, err := m.Update(t.Context(), j.ID, renamed); err != nil || got.Name != "renamed" {
			t.Errorf("Update() keeping the destination = %+v, %v; want saved", got, err)
		}
		moved := renamed
		moved.Dest.Bucket = "dst2"
		reader.writes["dst2"] = reader.writes["dst"]
		if _, err := m.Validate(t.Context(), j.ID, moved); problem(err) != want {
			t.Errorf("Validate(%s) moved = %v, want %s", j.ID, err, want)
		}
		if _, err := m.Update(t.Context(), j.ID, moved); problem(err) != want {
			t.Errorf("Update() into another refusing bucket = %v, want %s", err, want)
		}
		if _, err := m.DryRun(t.Context(), j.ID); problem(err) != want {
			t.Errorf("DryRun() = %v, want %s", err, want)
		}
		if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
			t.Fatalf("Run(): %v", err)
		}
		synctest.Wait()
		if got, _ := m.Get(j.ID); got.Run.State != StateFailed || len(reader.objects) != 0 {
			t.Errorf("run into the refusing bucket = %+v, objects %v; want failed, nothing written",
				got.Run, reader.objects)
		}
		out := Input{Name: "down", Mode: rclone.ModeCopy, Source: bucket, Dest: local}
		if err := validateNew(t.Context(), m, out); err != nil {
			t.Errorf("Validate() out of the refusing bucket = %v, want nil", err)
		}

		// A storage that cannot tell does not stop saving, but a run.
		reader.writes = map[string]error{"dst": rpc.Errorf(rpc.KindNetwork, "unreachable")}
		m.store = reader
		if err := validateNew(t.Context(), m, in); err != nil {
			t.Errorf("Validate() while the check fails = %v, want nil", err)
		}
		if _, err := m.DryRun(t.Context(), j.ID); rpc.AsError(err).Kind() != rpc.KindNetwork {
			t.Errorf("DryRun() while the check fails = %v, want kind %s", err, rpc.KindNetwork)
		}
	})
}
