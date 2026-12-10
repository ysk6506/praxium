package pgingestrun

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"iter"
	"strings"
	"testing"
	"time"
)

const incSourceJSON = `{"id":"src_inc","adapter":"http","connection":{"base_url":"https://api.example.test/v1","auth":{"kind":"none"}},"datasets":[
 {"id":"ds_sv","receive_mode":"incremental","incremental":{"cursor":"changed","param":"changed_since","full_every":"72h"},"request":{"path":"/servers"},"records_path":"items",
  "natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"mfr"},{"name":"serial"},{"name":"changed"}]}]}`

const incMapping = `{"feeds":[{"id":"f_sv","dataset":"ds_sv","object_type":"PhysicalServer","creates_objects":true,"retires_objects":true,"basis":"observed",
 "attributes":[{"attribute":"name","column":"asset_id"}],
 "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

func incPlan(t *testing.T) *ingest.Plan {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	src, err := ingest.ParseAdapterSource(strings.NewReader(incSourceJSON))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ingest.ParseMapping(strings.NewReader(incMapping))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ingest.CompileScale(reg, src, m)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// incSource is a source of servers, each with the time it changed; it gives the rows after the value it is asked with, as an adapter does.
type incSource struct {
	rows  map[string][2]string // asset_id -> serial, changed
	asked []string
}

func (s *incSource) ReadPages(_ context.Context, _ string, ds ingest.Dataset, opts ingest.PageOptions) iter.Seq2[ingest.Page, error] {
	s.asked = append(s.asked, opts.Since)
	return func(yield func(ingest.Page, error) bool) {
		var rows []ingest.Row
		for _, id := range incSorted(s.rows) {
			v := s.rows[id]
			if opts.Since != "" && ingest.CursorMax(ingest.CursorTime, opts.Since, v[1]) == opts.Since {
				continue
			}
			rows = append(rows, ingest.Row{Key: id, Line: len(rows) + 1, Fields: map[string]string{"asset_id": id, "mfr": "Zorvane", "serial": v[0], "changed": v[1]}})
		}
		yield(ingest.Page{Dataset: ds.ID, No: 1, Rows: rows, Last: true, End: ingest.Completeness{Complete: true}}, nil)
	}
}

func (s *incSource) Check(ctx context.Context, source string, ds ingest.Dataset) ingest.CheckResult {
	return ingest.CheckFirstPage(ctx, s, source, ds)
}

func incSorted(m map[string][2]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// incRun runs the source at a time with the kind of run and gives the report of the run, which has to end well.
func incRun(v *pgingestrig.FlwServer, t *testing.T, rd ingest.PageReader, kind string, at time.Time) ingest.FlowResult {
	t.Helper()
	v.Clock.Set(at)
	l, err := v.S.E.St.OpenRun(v.S.E.Ctx, ingest.RunOpen{KG: v.S.Kg.ID, Source: v.S.Plan.Source.ID, Owner: v.Owner, Term: time.Minute, DefinitionSet: v.Plans.DefinitionSet(), Kind: kind})
	if err != nil {
		t.Fatal(err)
	}
	f := pgingestrig.FlwFlowOf(v, nil)
	f.Reader = rd
	res, err := f.Run(v.S.E.Ctx, l, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run at %s ended at %+v: %v", at, res, err)
	}
	return res
}

func incStored(s *pgingestrig.RdfSetup, t *testing.T) (cursor string, fullAt time.Time) {
	t.Helper()
	cursor = s.E.Text(t, `SELECT COALESCE(cursor, '') FROM source_dataset WHERE src_no = $1 AND dataset_id = 'ds_sv'`, s.Ref.SrcNo)
	err := s.E.Admin.QueryRowContext(s.E.Ctx, `SELECT COALESCE(captured_at, 'epoch') FROM source_dataset WHERE src_no = $1 AND dataset_id = 'ds_sv'`, s.Ref.SrcNo).Scan(&fullAt)
	if err != nil {
		t.Fatal(err)
	}
	return cursor, fullAt.UTC()
}

// [REQ-124]
func TestIncTheFirstRunReadsWholeThenRunsReadAfterTheCursorAndANewWholeReadFindsWhatIsGone(t *testing.T) {
	s := pgingestrig.RdfNew(t, incPlan(t))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	rd := &incSource{rows: map[string][2]string{
		"SV1": {"sn1", "2031-01-01T00:00:01Z"}, "SV2": {"sn2", "2031-01-01T00:00:02Z"}, "SV3": {"sn3", "2031-01-01T00:00:03Z"}}}

	first := incRun(v, t, rd, ingest.RunKindIncremental, pgingestrig.RdfT0)
	if d := first.Report.Datasets[0]; d.Read != ingest.ReadFull || d.Coverage != "complete" || d.Records != 3 || rd.asked[0] != "" {
		t.Fatalf("a dataset with no cursor is read whole: %+v asked %q", d, rd.asked)
	}
	if cursor, at := incStored(s, t); cursor != "2031-01-01T00:00:03Z" || !at.Equal(pgingestrig.RdfT0) {
		t.Fatalf("the cursor is the biggest value seen and the whole read has its time: %q %s", cursor, at)
	}

	// SV2 changes, SV4 is new, SV3 is gone from the source
	delete(rd.rows, "SV3")
	rd.rows["SV2"] = [2]string{"sn2", "2031-01-02T00:00:00Z"}
	rd.rows["SV4"] = [2]string{"sn4", "2031-01-02T00:00:05Z"}
	second := incRun(v, t, rd, ingest.RunKindIncremental, pgingestrig.RdfT0.Add(time.Hour))
	d := second.Report.Datasets[0]
	if d.Read != ingest.ReadSince || d.Coverage != "seen_only" || d.Records != 2 || rd.asked[1] != "2031-01-01T00:00:03Z" {
		t.Fatalf("the next run reads after the cursor: %+v asked %q", d, rd.asked)
	}
	if d.Unseen != 0 || d.Deleted != 0 || second.Report.Coverage.SeenOnly != 1 || d.Added != 1 {
		t.Fatalf("a read after the cursor counts nothing that it did not show as gone: %+v", d)
	}
	if cursor, at := incStored(s, t); cursor != "2031-01-02T00:00:05Z" || !at.Equal(pgingestrig.RdfT0) {
		t.Fatalf("the cursor moved and the time of the whole read did not: %q %s", cursor, at)
	}

	// asked to read whole: the comparison sees that SV3 is not there
	third := incRun(v, t, rd, ingest.RunKindFull, pgingestrig.RdfT0.Add(2*time.Hour))
	d = third.Report.Datasets[0]
	if d.Read != ingest.ReadFull || d.Coverage != "complete" || d.Records != 3 || d.Unseen != 1 || rd.asked[2] != "" {
		t.Fatalf("a run asked to read whole finds what is gone: %+v asked %q", d, rd.asked)
	}
	if _, at := incStored(s, t); !at.Equal(pgingestrig.RdfT0.Add(2 * time.Hour)) {
		t.Fatalf("the time of the whole read: %s", at)
	}

	// the whole read is older than full_every (72h): the run that is not asked to read whole reads whole
	fourth := incRun(v, t, rd, ingest.RunKindIncremental, pgingestrig.RdfT0.Add(2*time.Hour+73*time.Hour))
	if d := fourth.Report.Datasets[0]; d.Read != ingest.ReadFull || rd.asked[3] != "" {
		t.Fatalf("an old whole read is read again: %+v", d)
	}
	fifth := incRun(v, t, rd, ingest.RunKindIncremental, pgingestrig.RdfT0.Add(2*time.Hour+74*time.Hour))
	if d := fifth.Report.Datasets[0]; d.Read != ingest.ReadSince || d.Records != 0 {
		t.Fatalf("and then after the cursor again, with nothing new: %+v", d)
	}
}

// [REQ-124]
func TestIncARunThatDoesNotSucceedLeavesTheCursorWhereItWas(t *testing.T) {
	s := pgingestrig.RdfNew(t, incPlan(t))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	rd := &incSource{rows: map[string][2]string{"SV1": {"sn1", "2031-01-01T00:00:01Z"}}}
	incRun(v, t, rd, ingest.RunKindIncremental, pgingestrig.RdfT0)
	rd.rows["SV2"] = [2]string{"sn2", "2031-01-02T00:00:00Z"}

	v.Guard = &flwGuard{verdict: ingest.GuardVerdict{Stop: true, Code: string(ingest.CodeGuardStop), Reasons: []ingest.GuardReason{{Code: ingest.GuardIncomplete, Stop: true}}}}
	v.Clock.Set(pgingestrig.RdfT0.Add(time.Hour))
	l, err := v.S.E.St.OpenRun(v.S.E.Ctx, ingest.RunOpen{KG: v.S.Kg.ID, Source: v.S.Plan.Source.ID, Owner: v.Owner, Term: time.Minute, DefinitionSet: v.Plans.DefinitionSet(), Kind: ingest.RunKindIncremental})
	if err != nil {
		t.Fatal(err)
	}
	f := pgingestrig.FlwFlowOf(v, nil)
	f.Reader = rd
	res, err := f.Run(v.S.E.Ctx, l, nil)
	if err != nil || res.End.Stage != ingest.RunCanceled {
		t.Fatalf("the guard stops the run: %+v %v", res.End, err)
	}
	if cursor, _ := incStored(s, t); cursor != "2031-01-01T00:00:01Z" {
		t.Fatalf("a canceled run moves no cursor: %q", cursor)
	}
	v.Guard = nil
	again := incRun(v, t, rd, ingest.RunKindIncremental, pgingestrig.RdfT0.Add(2*time.Hour))
	if d := again.Report.Datasets[0]; d.Read != ingest.ReadSince || d.Records != 1 || d.Added != 1 {
		t.Fatalf("the next run reads the same rows again: %+v", d)
	}
}

// [REQ-124]
func TestIncAMarkedOrChangedSourceIsReadWholeWhateverItsCursorSays(t *testing.T) {
	s := pgingestrig.RdfNew(t, incPlan(t))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	rd := &incSource{rows: map[string][2]string{"SV1": {"sn1", "2031-01-01T00:00:01Z"}}}
	incRun(v, t, rd, ingest.RunKindIncremental, pgingestrig.RdfT0)
	s.E.Exec(t, `UPDATE source_state SET full_receive = true WHERE src_no = $1`, s.Ref.SrcNo)
	res := incRun(v, t, rd, ingest.RunKindIncremental, pgingestrig.RdfT0.Add(time.Hour))
	if d := res.Report.Datasets[0]; d.Read != ingest.ReadFull || rd.asked[1] != "" {
		t.Fatalf("a source marked to be received whole is read whole: %+v", d)
	}
}
