package ingest

import (
	"context"
	"iter"
	"strings"
	"testing"
	"time"
)

// [REQ-124] The cursor of an incremental dataset: what it is compared by, what a read after it asks, and when a dataset is read whole.

func TestIncCursorMaxByKind(t *testing.T) {
	for _, c := range []struct{ kind, a, b, want string }{
		{CursorTime, "2026-01-02T03:04:05Z", "2026-01-02T03:04:06Z", "2026-01-02T03:04:06Z"},
		{CursorTime, "2026-01-02T03:04:05Z", "2026-01-02T03:04:05+09:00", "2026-01-02T03:04:05Z"}, // the later instant, not the later text
		{CursorTime, "", "2026-01-02", "2026-01-02"},
		{CursorTime, "2026-01-02 03:04:05.5+00", "2026-01-02T03:04:05Z", "2026-01-02 03:04:05.5+00"},
		{CursorTime, "not a time", "2026-01-02", "2026-01-02"},
		{CursorTime, "x", "y", ""},
		{CursorNumber, "9", "10", "10"}, // a number is no text
		{CursorNumber, "10.50", "10.5", "10.50"},
		{CursorNumber, "", "7", "7"},
	} {
		if got := CursorMax(c.kind, c.a, c.b); got != c.want {
			t.Errorf("CursorMax(%s, %q, %q) = %q, want %q", c.kind, c.a, c.b, got, c.want)
		}
	}
}

func TestIncReadIsWholeUntilAWholeReadIsDoneAndAgainWhenItIsOld(t *testing.T) {
	n := Incremental{Cursor: "changed", Overlap: "5m", FullEvery: "24h"}
	t0 := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		st    CursorState
		now   time.Time
		whole bool
		want  ReadPlan
	}{
		{"new", CursorState{}, t0, false, ReadPlan{Read: ReadFull}},
		{"a cursor and no whole read yet", CursorState{Cursor: "2026-01-02T02:00:00Z"}, t0, false, ReadPlan{Read: ReadFull}},
		{"after the cursor, less the overlap", CursorState{Cursor: "2026-01-02T02:00:00Z", FullAt: t0.Add(-time.Hour)}, t0, false,
			ReadPlan{Read: ReadSince, Since: "2026-01-02T01:55:00Z", CursorIn: "2026-01-02T02:00:00Z"}},
		{"the whole read is old", CursorState{Cursor: "2026-01-02T02:00:00Z", FullAt: t0.Add(-25 * time.Hour)}, t0, false, ReadPlan{Read: ReadFull}},
		{"asked to read whole", CursorState{Cursor: "2026-01-02T02:00:00Z", FullAt: t0.Add(-time.Hour)}, t0, true, ReadPlan{Read: ReadFull}},
		{"a cursor that is no time", CursorState{Cursor: "garbage", FullAt: t0.Add(-time.Hour)}, t0, false, ReadPlan{Read: ReadFull}},
	}
	for _, c := range cases {
		if got := PlanRead(n, c.st, c.now, c.whole); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	// no full_every is a week
	if got := PlanRead(Incremental{Cursor: "n", Kind: CursorNumber}, CursorState{Cursor: "40", FullAt: t0.Add(-6 * 24 * time.Hour)}, t0, false); got.Read != ReadSince || got.Since != "40" {
		t.Errorf("a week is the default: %+v", got)
	}
	if got := PlanRead(Incremental{Cursor: "n", Kind: CursorNumber}, CursorState{Cursor: "40", FullAt: t0.Add(-8 * 24 * time.Hour)}, t0, false); got.Read != ReadFull {
		t.Errorf("a week is the default: %+v", got)
	}
}

// incSink keeps the pages the intake stages.
type incSink struct{ rows []string }

func (s *incSink) Stage(_ context.Context, sp StagePage) error {
	for _, r := range sp.Records {
		s.rows = append(s.rows, r.Key)
	}
	return nil
}

// incReader is a source with rows that have a cursor column: it gives the rows after Since, as an adapter does, and says the dataset was read whole.
type incReader struct {
	rows  [][2]string // key, changed
	asked []string
}

func (r *incReader) ReadPages(_ context.Context, _ string, ds Dataset, opts PageOptions) iter.Seq2[Page, error] {
	r.asked = append(r.asked, opts.Since)
	return func(yield func(Page, error) bool) {
		var rows []Row
		for i, kv := range r.rows {
			if opts.Since != "" && CursorMax(ds.Incremental.CursorKind(), opts.Since, kv[1]) == opts.Since {
				continue
			}
			rows = append(rows, Row{Key: kv[0], Line: i + 1, Fields: map[string]string{"id": kv[0], "changed": kv[1]}})
		}
		yield(Page{Dataset: ds.ID, No: 1, Rows: rows, Last: true, End: Completeness{Complete: true}}, nil)
	}
}

func incPlan(t *testing.T) *Plan {
	t.Helper()
	src, err := ParseAdapterSource(strings.NewReader(`{"id":"src_inc","adapter":"postgres",
"connection":{"host":"db.example.test","port":5432,"database":"d","credential":{"secret_id":"sec_x"},"sslmode":"verify-full"},
"datasets":[{"id":"ds_a","table":"items","receive_mode":"incremental","incremental":{"cursor":"changed"},"natural_key":["id"],"columns":[{"name":"id"},{"name":"changed"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	return &Plan{Source: src}
}

func TestIncIntakeReadsAfterTheCursorAndKeepsTheBiggestValue(t *testing.T) {
	rd := &incReader{rows: [][2]string{{"a", "2026-01-01T00:00:00Z"}, {"b", "2026-01-03T00:00:00Z"}, {"c", "2026-01-02T00:00:00Z"}}}
	plan := incPlan(t)
	in := func(p ReadPlan) (DatasetIntake, *incSink) {
		sink := &incSink{}
		rep, err := Intake{Reader: rd, Sink: sink, Plan: plan, Reads: map[string]ReadPlan{"ds_a": p}}.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return rep.Datasets[0], sink
	}
	whole, sink := in(ReadPlan{Read: ReadFull})
	if len(sink.rows) != 3 || whole.CursorOut != "2026-01-03T00:00:00Z" || !whole.Complete || whole.SeenOnly || whole.Coverage() != CoverageComplete {
		t.Fatalf("a whole read gives every row, its biggest cursor and is complete: %+v %v", whole, sink.rows)
	}
	rd.rows = append(rd.rows, [2]string{"d", "2026-01-04T00:00:00Z"})
	since, sink := in(ReadPlan{Read: ReadSince, Since: "2026-01-03T00:00:00Z", CursorIn: "2026-01-03T00:00:00Z"})
	if got := strings.Join(sink.rows, ","); got != "d" || rd.asked[len(rd.asked)-1] != "2026-01-03T00:00:00Z" {
		t.Fatalf("a read after the cursor asks with it and gets only what is past it: %q, asked %q", got, rd.asked)
	}
	if since.CursorOut != "2026-01-04T00:00:00Z" || since.Complete || !since.SeenOnly || since.Coverage() != CoverageSeenOnly || since.Read != ReadSince {
		t.Fatalf("a read after the cursor is what was seen, and moves the cursor: %+v", since)
	}
	none, _ := in(ReadPlan{Read: ReadSince, Since: "2026-01-04T00:00:00Z", CursorIn: "2026-01-04T00:00:00Z"})
	if none.CursorOut != "2026-01-04T00:00:00Z" || none.Records != 0 {
		t.Fatalf("a read that finds nothing keeps the cursor it began with: %+v", none)
	}
}

func TestIncAReadAfterTheCursorIsNoReasonToStopTheRun(t *testing.T) {
	in := GuardInput{Datasets: []string{"ds_a", "ds_b"}, Received: []ReportDataset{
		{Dataset: "ds_a", Coverage: string(CoverageSeenOnly), Read: ReadSince}, {Dataset: "ds_b", Coverage: string(CoverageComplete)}}}
	if r, ok := incompleteReason(in); ok {
		t.Fatalf("a read after a cursor is seen only by design: %+v", r)
	}
	in.Received[0].Read = ""
	if r, ok := incompleteReason(in); !ok || r.SeenOnly != 1 {
		t.Fatalf("a dataset that is seen only by chance is still the reason: %+v %v", r, ok)
	}
}

func (r *incReader) Check(ctx context.Context, source string, ds Dataset) CheckResult {
	return CheckFirstPage(ctx, r, source, ds)
}

// [REQ-127] A run of events gives the datasets that have events: a dataset it does not give is not one that was left out.
func TestIncARunOfEventsLeavesNoDatasetOutByNotGivingIt(t *testing.T) {
	in := GuardInput{Datasets: []string{"ds_a", "ds_b"}, Received: []ReportDataset{{Dataset: "ds_a", Coverage: string(CoverageSeenOnly), Read: ReadEvents}}}
	if r, ok := incompleteReason(in); ok {
		t.Fatalf("a run of events: %+v", r)
	}
	in.Received[0].Read = ""
	if r, ok := incompleteReason(in); !ok || r.LeftOut != 1 || r.SeenOnly != 1 {
		t.Fatalf("a run that is not of events leaves the dataset it does not give out: %+v", r)
	}
}
