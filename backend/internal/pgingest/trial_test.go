package pgingest

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

// trlOpen opens a trial of a source with the limits given.
func trlOpen(t *testing.T, e *pgiEnv, source string, max int, now time.Time) (TrialRow, error) {
	t.Helper()
	return e.st.OpenTrial(e.ctx, TrialOpen{KG: "kg-trl", Source: source, CreatedBy: "u-editor", Owner: "owner-a", Read: "incremental",
		Candidate: json.RawMessage(`{"content_hash":"sha256:00","change_class":"mapping","items":[]}`), Limits: json.RawMessage(`{"max_requests":1,"max_records":1,"max_seconds":1}`),
		Now: now, Keep: 24 * time.Hour, MaxConcurrent: max})
}

// [REQ-1515] [REQ-1519]
// A trial gets a schema of its own when it is opened, keeps the rows it reads there and in order, and the schema is gone when the trial ends, whichever way it
// ended; the record stays, with its result, until its time is up.
func TestTrlATrialHasASchemaOfItsOwnThatEndsWithIt(t *testing.T) {
	e := pgiOpen(t)
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	row, err := trlOpen(t, e, "src_a", 2, now)
	if err != nil {
		t.Fatal(err)
	}
	if schemas, _ := e.st.TrialSchemas(e.ctx); !slices.Equal(schemas, []string{TrialSchema(row.No)}) {
		t.Fatalf("the schemas after an open: %v", schemas)
	}
	if err := e.st.PutTrialRows(e.ctx, row.No, "ds", 0, []json.RawMessage{json.RawMessage(`{"Key":"k1"}`), json.RawMessage(`{"Key":"k2"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.PutTrialRows(e.ctx, row.No, "ds", 2, []json.RawMessage{json.RawMessage(`{"Key":"k3"}`)}); err != nil {
		t.Fatal(err)
	}
	rows, err := e.st.TrialRows(e.ctx, row.No, "ds")
	if err != nil || len(rows) != 3 || string(rows[0]) != `{"Key": "k1"}` || string(rows[2]) != `{"Key": "k3"}` {
		t.Fatalf("the rows kept: %v %v", rows, err)
	}
	if err := e.st.MoveTrial(e.ctx, row.No, TrialComputing, json.RawMessage(`{"requests":1}`)); err != nil {
		t.Fatal(err)
	}
	ended, err := e.st.EndTrial(e.ctx, row.No, TrialSucceeded, json.RawMessage(`{"requests":1}`), json.RawMessage(`{"end":{"code":null}}`), now.Add(time.Second))
	if err != nil || !ended {
		t.Fatalf("the end: %v %v", ended, err)
	}
	if schemas, _ := e.st.TrialSchemas(e.ctx); len(schemas) != 0 {
		t.Errorf("the schema of a trial that ended is left: %v", schemas)
	}
	got, err := e.st.ReadTrial(e.ctx, row.No)
	if err != nil || got.Stage != TrialSucceeded || got.EndedAt.IsZero() || string(got.Result) != `{"end": {"code": null}}` || !got.ExpiresAt.Equal(now.Add(24*time.Hour)) {
		t.Errorf("the record of an ended trial: %+v %v", got, err)
	}
	if again, err := e.st.EndTrial(e.ctx, row.No, TrialFailed, nil, json.RawMessage(`{}`), now); err != nil || again {
		t.Errorf("a trial that was over is ended again: %v %v", again, err)
	}
}

// [REQ-1515]
// A source has one trial at a time and the server has the most it is told to run: the next is refused with what limit it passed, and opens when one ends.
func TestTrlTheTrialsAtOnceAreLimitedForTheSourceAndForTheServer(t *testing.T) {
	e := pgiOpen(t)
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	first, err := trlOpen(t, e, "src_a", 2, now)
	if err != nil {
		t.Fatal(err)
	}
	var busy *TrialBusy
	if _, err := trlOpen(t, e, "src_a", 2, now); !errors.As(err, &busy) || busy.What != "source" || busy.Limit != 1 {
		t.Errorf("a second trial of a source: %v", err)
	}
	if _, err := trlOpen(t, e, "src_b", 2, now); err != nil {
		t.Fatalf("a trial of another source: %v", err)
	}
	if _, err := trlOpen(t, e, "src_c", 2, now); !errors.As(err, &busy) || busy.What != "server" || busy.Limit != 2 {
		t.Errorf("a third trial of the server: %v", err)
	}
	if _, err := e.st.EndTrial(e.ctx, first.No, TrialCanceled, nil, json.RawMessage(`{}`), now); err != nil {
		t.Fatal(err)
	}
	if _, err := trlOpen(t, e, "src_c", 2, now); err != nil {
		t.Errorf("a trial after one ended: %v", err)
	}
	if schemas, _ := e.st.TrialSchemas(e.ctx); len(schemas) != 2 {
		t.Errorf("the schemas of the two trials that are open: %v", schemas)
	}
}

// [REQ-1515] [REQ-1519]
// What a trial leaves behind is let go of: the trials a server that stopped was running end as failed, a schema no open trial owns is dropped, and a row whose
// time is up is deleted.
func TestTrlTheSweepLetsGoOfWhatAStoppedServerAndTheTimeLeave(t *testing.T) {
	e := pgiOpen(t)
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	row, err := trlOpen(t, e, "src_a", 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.admin.ExecContext(e.ctx, `CREATE SCHEMA trial_999`); err != nil {
		t.Fatal(err)
	}
	if n, err := e.st.SweepTrials(e.ctx, now, "", nil); err != nil || n != 1 {
		t.Fatalf("a sweep that leaves the open trial: %d %v", n, err)
	}
	if schemas, _ := e.st.TrialSchemas(e.ctx); !slices.Equal(schemas, []string{TrialSchema(row.No)}) {
		t.Errorf("the schemas after the sweep: %v", schemas)
	}
	if _, err := e.st.SweepTrials(e.ctx, now, "owner-a", json.RawMessage(`{"end":{"code":"lost"}}`)); err != nil {
		t.Fatal(err)
	}
	got, err := e.st.ReadTrial(e.ctx, row.No)
	if err != nil || got.Stage != TrialFailed || string(got.Result) != `{"end": {"code": "lost"}}` {
		t.Errorf("the trial of a server that stopped: %+v %v", got, err)
	}
	if schemas, _ := e.st.TrialSchemas(e.ctx); len(schemas) != 0 {
		t.Errorf("the schema of the trial of a server that stopped is dropped with it: %v", schemas)
	}
	if _, err := e.st.SweepTrials(e.ctx, now.Add(25*time.Hour), "", nil); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := e.admin.QueryRowContext(e.ctx, `SELECT count(*) FROM trial_ingest`).Scan(&left); err != nil || left != 0 {
		t.Errorf("the rows whose time is up: %d %v", left, err)
	}
}
