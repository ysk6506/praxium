package ingestsvc_test

import (
	"fmt"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-225]
// A refresh reads the records it names again, through the reader of the source, and only those: the run reads one record of two, what it
// read is what was seen so nothing of the other record is closed, and a key the source does not have makes no deletion. What it names has to
// be a dataset of the source and some keys.
func TestPshARefreshReadsOnlyTheRecordsItNamesAndMakesNoDeletion(t *testing.T) {
	e := svcOpen(t)
	rd := e.svcDefineSmall("src_ref")
	s, _ := e.svcService("srv-a", nil)
	no, err := s.Start(e.ctx, "svc", "src_ref", nil)
	if err != nil {
		t.Fatal(err)
	}
	e.svcAwait(no)
	head := e.svcHead(e.kg.ID)
	reads := rd.svcReads()

	for name, targets := range map[string][]ingest.RefreshTarget{
		"nothing named":    nil,
		"another dataset":  {{Dataset: "ds_other", Keys: []string{"a"}}},
		"a dataset twice":  {{Dataset: "ds_src_ref", Keys: []string{"a"}}, {Dataset: "ds_src_ref", Keys: []string{"b"}}},
		"a dataset no key": {{Dataset: "ds_src_ref"}},
		"an empty key":     {{Dataset: "ds_src_ref", Keys: []string{" "}}},
	} {
		if _, err := s.Refresh(e.ctx, "svc", "src_ref", targets, nil); !svcCodeIs(err, kernel.CodeInvalidValue) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.Refresh(e.ctx, "svc", "src_none", []ingest.RefreshTarget{{Dataset: "d", Keys: []string{"a"}}}, nil); !svcCodeIs(err, kernel.CodeNotFound) {
		t.Errorf("a source that is not there: %v", err)
	}
	if rd.svcReads() != reads {
		t.Fatal("a refresh that was refused read the source")
	}

	one, err := s.Refresh(e.ctx, "svc", "src_ref", []ingest.RefreshTarget{{Dataset: "ds_src_ref", Keys: []string{"src_ref-1"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(one); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the refresh came out as %+v: %v", d.res, d.err)
	}
	run, err := s.Get(e.ctx, one)
	if err != nil || run.Trigger != ingest.TriggerRefresh || len(run.Report.Datasets) != 1 {
		t.Fatalf("the refresh as read: %+v %v", run, err)
	}
	ds := run.Report.Datasets[0]
	if ds.Records != 1 || ds.Unchanged != 1 || ds.Deleted != 0 || ds.Coverage != string(ingest.CoverageSeenOnly) {
		t.Fatalf("the dataset of the refresh: %+v", ds)
	}
	if rd.svcReads() != reads+1 {
		t.Errorf("the source was read %d times by the refresh", rd.svcReads()-reads)
	}

	none, err := s.Refresh(e.ctx, "svc", "src_ref", []ingest.RefreshTarget{{Dataset: "ds_src_ref", Keys: []string{"src_ref-9"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.svcAwait(none)
	run, _ = s.Get(e.ctx, none)
	if run.Stage != string(ingest.RunSucceeded) || run.Report.Datasets[0].Records != 0 || run.Report.Datasets[0].Deleted != 0 {
		t.Fatalf("the refresh of a key the source does not have: %s %+v", run.Stage, run.Report.Datasets)
	}
	if got := e.svcHead(e.kg.ID); got.Sum != head.Sum || got.Rows != head.Rows {
		t.Errorf("a refresh changed the KG that the source did not change: %x then %x", head.Sum, got.Sum)
	}
}

// [REQ-238]
// The content of raw records is taken out by key: the cells of the named record are gone and its hash stays, so the run that reads the same
// row finds the same input and does not bring the content back; another record is as it was. A source with a run that is not over, a source
// the KG does not have, and keys that are none or too many are refused.
func TestPshTheContentOfARawRecordIsTakenOutAndTheSameRowDoesNotBringItBack(t *testing.T) {
	e := svcOpen(t)
	rd := e.svcDefineSmall("src_msk")
	s, _ := e.svcService("srv-a", nil)
	no, err := s.Start(e.ctx, "svc", "src_msk", nil)
	if err != nil {
		t.Fatal(err)
	}
	e.svcAwait(no)
	table := fmt.Sprintf(`"%s".raw_record`, pgschema.SchemaName(e.svcInt(`SELECT kg_no FROM kg_catalog WHERE kg_id = $1`, e.kg.ID.String())))
	masked := func() int64 { return e.svcInt(`SELECT count(*) FROM ` + table + ` WHERE cardinality(fields) = 0`) }
	if masked() != 0 || e.svcInt(`SELECT count(*) FROM `+table) != 2 {
		t.Fatalf("before the mask: %d masked of %d", masked(), e.svcInt(`SELECT count(*) FROM `+table))
	}
	var hash string
	if err := e.admin.QueryRow(`SELECT encode(raw_hash, 'hex') FROM ` + table + ` WHERE key = 'src_msk-1'`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	for name, keys := range map[string][]string{"no key": nil, "too many": make([]string, ingest.MaxRefreshKeys+1)} {
		if _, err := s.MaskRaw(e.ctx, "svc", "src_msk", "ds_src_msk", keys); !svcCodeIs(err, kernel.CodeInvalidValue) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.MaskRaw(e.ctx, "svc", "src_msk", "ds_none", []string{"a"}); !svcCodeIs(err, kernel.CodeNotFound) {
		t.Errorf("a dataset the KG does not have: %v", err)
	}
	n, err := s.MaskRaw(e.ctx, "svc", "src_msk", "ds_src_msk", []string{"src_msk-1", "src_msk-9"})
	if err != nil || n != 1 || masked() != 1 {
		t.Fatalf("the mask took %d (%v), and %d are masked", n, err, masked())
	}
	var after string
	if err := e.admin.QueryRow(`SELECT encode(raw_hash, 'hex') FROM ` + table + ` WHERE key = 'src_msk-1' AND cardinality(fields) = 0`).Scan(&after); err != nil || after != hash {
		t.Fatalf("the masked record has the hash %q (%v), wanted %q", after, err, hash)
	}
	if again, err := s.MaskRaw(e.ctx, "svc", "src_msk", "ds_src_msk", []string{"src_msk-1"}); err != nil || again != 0 {
		t.Errorf("a record that was masked, masked again: %d %v", again, err)
	}
	// the same row again: nothing changed, so the content stays out
	next, err := s.Start(e.ctx, "svc", "src_msk", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(next); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	run, _ := s.Get(e.ctx, next)
	if ds := run.Report.Datasets[0]; ds.Unchanged != 2 || ds.Modified != 0 {
		t.Errorf("the run after the mask: %+v", ds)
	}
	if masked() != 1 {
		t.Errorf("%d records are masked after the same rows were read again, wanted 1", masked())
	}
	// a run that is not over keeps the records from being masked
	gate := rd.svcHold()
	open, err := s.Start(e.ctx, "svc", "src_msk", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-rd.entered
	if _, err := s.MaskRaw(e.ctx, "svc", "src_msk", "ds_src_msk", []string{"src_msk-2"}); !svcCodeIs(err, ingest.CodeRunOpen) {
		t.Errorf("a mask while a run is going on: %v", err)
	}
	close(gate)
	e.svcAwait(open)
}
