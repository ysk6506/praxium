package pgingest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-219] The records a KG keeps for a dataset are read for the candidate KG: whole when they fit the limit, else a sample that is the same on the next read.
func TestStoredRecordsAreReadWholeOrAsTheSameSample(t *testing.T) {
	e := pgiOpen(t)
	kg := e.kg(t, 61)
	plan := pgiPlan(t, pgiSourceJSON, pgiMappingJSON)
	ref := e.attach(t, kg, plan)
	var rows []string
	for i := range 60 {
		rows = append(rows, fmt.Sprintf("(%d, %d, 'SV%02d', '\\x00', ARRAY['SV%02d','sn%d','Zorvane','RK1','on'], 1, %d, 0)", ref.SrcNo, ref.Datasets["ds_servers"], i, i, i, i+1))
	}
	e.exec(t, "INSERT INTO "+pgiTable(ref, "raw_record")+" (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate) VALUES "+strings.Join(rows, ","))

	all, err := e.st.StoredRecords(e.ctx, kg.ID, plan.Source.ID, "ds_servers", 100)
	if err != nil {
		t.Fatal(err)
	}
	if all.Total != 60 || len(all.Keys) != 60 || all.Sampled || all.Keys[0] != "SV00" || all.Cells[3][1] != "sn3" || len(all.Cells[3]) != 5 {
		t.Fatalf("every record, in the order of the key: %+v", all.Keys[:3])
	}
	part, err := e.st.StoredRecords(e.ctx, kg.ID, plan.Source.ID, "ds_servers", 20)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := e.st.StoredRecords(e.ctx, kg.ID, plan.Source.ID, "ds_servers", 20)
	if part.Total != 60 || !part.Sampled || len(part.Keys) == 0 || len(part.Keys) > 20 || strings.Join(part.Keys, ",") != strings.Join(again.Keys, ",") {
		t.Fatalf("a sample of at most 20 that is the same again: %d %v", len(part.Keys), part.Sampled)
	}
	rows2, err := ingest.RowsOf(all, []string{"asset_id", "serial", "manufacturer", "rack_tag", "power_state"})
	if err != nil || rows2[2].Fields["serial"] != "sn2" || rows2[2].Key != "SV02" {
		t.Fatalf("the cells are the declared columns: %v %+v", err, rows2[2])
	}
	none, err := e.st.StoredRecords(e.ctx, kg.ID, plan.Source.ID, "ds_vms", 10)
	if err != nil || none.Total != 0 || len(none.Keys) != 0 {
		t.Fatalf("a dataset with no record: %v %+v", err, none)
	}
	gone, err := e.st.StoredRecords(e.ctx, kg.ID, "no_such_source", "ds_vms", 10)
	if err != nil || gone.Total != 0 {
		t.Fatalf("a source the KG does not have: %v %+v", err, gone)
	}
}

// [REQ-220] [REQ-418]
// The sets that were merged with a high grade note the sources they reach: a source waits until a person confirms its run, a set of a lower grade holds nothing,
// and a source another set reaches is not held by this one.
func TestFirstApplyIsHeldUntilAPersonConfirmsTheRun(t *testing.T) {
	e := pgiOpen(t)
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := e.st.RecordFirstApply(e.ctx, 5, []string{"src_a"}, "R1", "P-1", now); err == nil {
		t.Fatal("a grade below R2 holds no first apply")
	}
	if err := e.st.RecordFirstApply(e.ctx, 5, nil, "R3", "P-1", now); err != nil {
		t.Fatalf("a set that reaches no source notes nothing: %v", err)
	}
	if err := e.st.RecordFirstApply(e.ctx, 5, []string{"src_a", "src_b"}, "R2", "P-1", now); err != nil {
		t.Fatal(err)
	}
	if err := e.st.RecordFirstApply(e.ctx, 5, []string{"src_a"}, "R2", "P-1", now); err != nil {
		t.Fatalf("noting the same set twice is the same: %v", err)
	}
	if err := e.st.RecordFirstApply(e.ctx, 6, []string{"src_a"}, "R3", "P-2", now); err != nil {
		t.Fatal(err)
	}
	g, pending, err := e.st.FirstApplyPending(e.ctx, "src_a")
	if err != nil || !pending || g != "R3" {
		t.Fatalf("the highest grade of the sets that wait: %q %v %v", g, pending, err)
	}
	if _, pending, _ = e.st.FirstApplyPending(e.ctx, "src_c"); pending {
		t.Fatal("a source that no set reaches does not wait")
	}
	if err := e.st.ConfirmFirstApply(e.ctx, "src_a", "run 9", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, pending, _ = e.st.FirstApplyPending(e.ctx, "src_a"); pending {
		t.Fatal("a confirmed run applied the newest set: the wait is over for all the sets that were before it")
	}
	if _, pending, _ = e.st.FirstApplyPending(e.ctx, "src_b"); !pending {
		t.Fatal("another source still waits")
	}
}
