package pgingest

import (
	"slices"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The tests of what the service of the runs asks of the record of runs (ADR-0134). Every helper they add starts with rrq, so that none
// meets a name of another test file of this folder; they declare no method.

// rrqPut puts a source of one dataset to the KG and gives its number.
func rrqPut(t *testing.T, e *pgiEnv, kg graph.KG, source string) int64 {
	t.Helper()
	no, err := e.st.PutSource(e.ctx, kg.ID, source, []string{"ds_" + source})
	if err != nil {
		t.Fatal(err)
	}
	return no
}

// rrqOpen opens a run of the source with what the person accepted.
func rrqOpen(t *testing.T, e *pgiEnv, kg graph.KG, source, owner string, accept ...string) ingest.RunLease {
	t.Helper()
	l, err := e.st.OpenRunAsked(e.ctx, ingest.RunOpen{KG: kg.ID, Source: source, Owner: owner, Term: time.Minute}, accept)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func rrqRead(t *testing.T, e *pgiEnv, no int64) ingest.RunRecord {
	t.Helper()
	r, err := e.st.ReadRun(e.ctx, no)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// [REQ-713] [REQ-714]
// A run opened with what the person asked keeps the safeguards accepted, sorted and each once, in the table beside the record of runs;
// a reader is given the run without the server that holds it. A cancel is kept once, at the time of the first ask, for a run opened
// without a row of requests too; a run that is over or not there is refused, and the rows go with the run.
func TestRrqARunKeepsWhatThePersonAskedOfItAndTheCancelOnce(t *testing.T) {
	e := pgiOpen(t)
	kg := e.kg(t, 1)
	rrqPut(t, e, kg, "src_a")
	if got := rrqColumns(t, e, pgschema.TableSyncRunRequest); !slices.Equal(got, pgschema.SyncRunRequestColumns()) {
		t.Fatalf("the table of the requests has the columns %v, the names say %v", got, pgschema.SyncRunRequestColumns())
	}
	l := rrqOpen(t, e, kg, "src_a", "srv-a", "mass_loss", "first_apply", "mass_loss")
	r := rrqRead(t, e, l.No)
	if r.KG != kg.ID || r.Source != "src_a" || r.Stage != ingest.RunReceiving || r.Kind != ingest.RunKindFull || r.Trigger != ingest.TriggerManual ||
		r.ApplyMode != ingest.ApplyAutomatic || !slices.Equal(r.Accept, []string{"first_apply", "mass_loss"}) || r.StartedAt.IsZero() || !r.EndedAt.IsZero() ||
		!r.CancelAskedAt.IsZero() || r.EndClass != "" || r.EndCode != "" || len(r.Totals.Receive) != 0 {
		t.Fatalf("the run as a reader sees it: %+v", r)
	}
	if asked, err := e.st.CancelAsked(e.ctx, l.No); err != nil || asked {
		t.Fatalf("a run no one canceled is asked to cancel: %v %v", asked, err)
	}
	if err := e.st.AskCancel(e.ctx, l.No); err != nil {
		t.Fatal(err)
	}
	first := rrqRead(t, e, l.No).CancelAskedAt
	e.exec(t, `UPDATE sync_run_request SET cancel_requested_at = cancel_requested_at - interval '1 hour' WHERE run_no = $1`, l.No)
	first = first.Add(-time.Hour)
	if err := e.st.AskCancel(e.ctx, l.No); err != nil {
		t.Fatal(err)
	}
	if asked, err := e.st.CancelAsked(e.ctx, l.No); err != nil || !asked || !rrqRead(t, e, l.No).CancelAskedAt.Equal(first) {
		t.Fatalf("the cancel is not kept once at its first time: %v %v %s", asked, err, rrqRead(t, e, l.No).CancelAskedAt)
	}
	if err := e.st.EndRun(e.ctx, l, ingest.RunEnd{Stage: ingest.RunFailed, Class: ingest.EndConfig, Code: "c", Reason: "words"}); err != nil {
		t.Fatal(err)
	}
	if r := rrqRead(t, e, l.No); r.EndedAt.IsZero() || r.EndClass != ingest.EndConfig || r.EndCode != "c" || r.EndReason != "words" || r.Stage != ingest.RunFailed {
		t.Fatalf("the end of the run: %+v", r)
	}
	if err := e.st.AskCancel(e.ctx, l.No); !pgiCodeIs(err, ingest.CodeRunStage) {
		t.Errorf("a cancel of a run that is over: %v", err)
	}
	plain := e.open(t, kg, "src_a", "srv-a")
	if r := rrqRead(t, e, plain.No); r.Accept == nil || len(r.Accept) != 0 {
		t.Errorf("a run opened without requests accepts %v", r.Accept)
	}
	if err := e.st.AskCancel(e.ctx, plain.No); err != nil || rrqRead(t, e, plain.No).CancelAskedAt.IsZero() {
		t.Errorf("the cancel of a run opened without requests: %v", err)
	}
	for name, err := range map[string]error{"read": rrqErr(e.st.ReadRun(e.ctx, 999)), "ask": e.st.AskCancel(e.ctx, 999), "asked": rrqErr(e.st.CancelAsked(e.ctx, 999))} {
		if !pgiCodeIs(err, kernel.CodeNotFound) {
			t.Errorf("%s of a run that is not there: %v", name, err)
		}
	}
	if _, err := e.st.OpenRunAsked(e.ctx, ingest.RunOpen{KG: kg.ID, Source: "src_a", Owner: "srv-a", Term: time.Minute}, nil); !pgiCodeIs(err, ingest.CodeRunOpen) {
		t.Errorf("a second run of a source with one open: %v", err)
	}
	if _, err := e.st.OpenRunAsked(e.ctx, ingest.RunOpen{KG: kg.ID, Source: "src_a"}, nil); !pgiCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a run opened by no server: %v", err)
	}
	if err := e.st.EndRun(e.ctx, plain, ingest.RunEnd{Stage: ingest.RunCanceled}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DetachSource(e.ctx, kg.ID, "src_a"); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM sync_run_request`); n != 0 {
		t.Errorf("%d rows of requests outlive their runs", n)
	}
}

func rrqErr[T any](_ T, err error) error { return err }

// rrqColumns are the columns of a shared table, in their order.
func rrqColumns(t *testing.T, e *pgiEnv, table string) []string {
	t.Helper()
	rows, err := e.admin.QueryContext(e.ctx, `SELECT column_name FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1 ORDER BY ordinal_position`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// [REQ-714]
// The runs a server takes over when it starts are the runs that are not over that it holds itself, whatever their lease, and the ones
// whose lease ran out or that no one holds; a run of another server with a lease alive and a run that is over are not among them.
func TestRrqTheRunsToTakeOverAreTheOwnOnesAndTheOnesWhoseLeaseRanOut(t *testing.T) {
	e := pgiOpen(t)
	kg := e.kg(t, 1)
	for _, s := range []string{"s1", "s2", "s3", "s4", "s5"} {
		rrqPut(t, e, kg, s)
	}
	own := rrqOpen(t, e, kg, "s1", "srv-a")
	alive := rrqOpen(t, e, kg, "s2", "srv-b")
	expired := rrqOpen(t, e, kg, "s3", "srv-b")
	e.expire(t, expired.No)
	none := rrqOpen(t, e, kg, "s4", "srv-b")
	e.exec(t, `UPDATE sync_run SET lease_until = NULL WHERE run_no = $1`, none.No)
	over := rrqOpen(t, e, kg, "s5", "srv-a")
	if err := e.st.EndRun(e.ctx, over, ingest.RunEnd{Stage: ingest.RunCanceled}); err != nil {
		t.Fatal(err)
	}
	for owner, want := range map[string][]int64{"srv-a": {own.No, expired.No, none.No}, "srv-b": {alive.No, expired.No, none.No}, "srv-c": {expired.No, none.No}} {
		got, err := e.st.RunsToTakeOver(e.ctx, owner)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s takes over %v, not %v: %v", owner, got, want, err)
		}
	}
}

// [REQ-713]
// A list of runs is newest first, one page at a time from the run it goes on from, and picks by the KG, the source and the stages; the
// numbers of the sources of a KG are the ones putting them gave.
func TestRrqAListOfRunsIsNewestFirstPickedByKGSourceAndStage(t *testing.T) {
	e := pgiOpen(t)
	one, two := e.kg(t, 1), e.kg(t, 2)
	a, b := rrqPut(t, e, one, "src_a"), rrqPut(t, e, one, "src_b")
	rrqPut(t, e, two, "src_c")
	if again := rrqPut(t, e, one, "src_a"); again != a {
		t.Errorf("putting a source again gave %d, not %d", again, a)
	}
	nos, err := e.st.SourcesOf(e.ctx, one.ID)
	if err != nil || len(nos) != 2 || nos["src_a"] != a || nos["src_b"] != b {
		t.Fatalf("the sources of the KG: %v %v", nos, err)
	}
	var ended []int64
	for i := 0; i < 3; i++ {
		l := rrqOpen(t, e, one, "src_a", "srv-a")
		if err := e.st.EndRun(e.ctx, l, ingest.RunEnd{Stage: ingest.RunSucceeded}); err != nil {
			t.Fatal(err)
		}
		ended = append(ended, l.No)
	}
	open := rrqOpen(t, e, one, "src_b", "srv-a")
	other := rrqOpen(t, e, two, "src_c", "srv-a", "mass_loss")
	cases := []struct {
		name string
		f    ingest.RunFilter
		want []int64
	}{
		{"every run", ingest.RunFilter{}, []int64{other.No, open.No, ended[2], ended[1], ended[0]}},
		{"a KG", ingest.RunFilter{KG: one.ID}, []int64{open.No, ended[2], ended[1], ended[0]}},
		{"a source", ingest.RunFilter{Source: "src_a"}, []int64{ended[2], ended[1], ended[0]}},
		{"the stages", ingest.RunFilter{Stages: []ingest.RunStage{ingest.RunReceiving}}, []int64{other.No, open.No}},
		{"a page", ingest.RunFilter{KG: one.ID, Limit: 2}, []int64{open.No, ended[2]}},
		{"the next page", ingest.RunFilter{KG: one.ID, Limit: 2, Before: ended[2]}, []int64{ended[1], ended[0]}},
		{"none", ingest.RunFilter{Source: "src_none"}, []int64{}},
	}
	for _, c := range cases {
		got, err := e.st.ListRuns(e.ctx, c.f)
		if err != nil {
			t.Fatal(err)
		}
		nos := []int64{}
		for _, r := range got {
			nos = append(nos, r.No)
		}
		if !slices.Equal(nos, c.want) {
			t.Errorf("%s: %v, not %v", c.name, nos, c.want)
		}
	}
	got, err := e.st.ListRuns(e.ctx, ingest.RunFilter{KG: two.ID})
	if err != nil || len(got) != 1 || got[0].KG != two.ID || got[0].Source != "src_c" || !slices.Equal(got[0].Accept, []string{"mass_loss"}) {
		t.Errorf("the run of the second KG: %+v %v", got, err)
	}
}
