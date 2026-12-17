package pgingest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-1920]
// The raw records of a dataset are read a page at a time in the order of their keys with their cells, whether they were received with the declaration that is
// current, their fate, and whether their content was taken out; a source the KG has not got and a dataset the source does not have give an empty page that
// says it is not attached. Nothing is written.
func TestWfbTheRawRecordsOfADatasetComeAPageAtATimeWithTheirCellsAndFates(t *testing.T) {
	e := pgiOpen(t)
	kg := e.kg(t, 71)
	plan := pgiPlan(t, pgiSourceJSON, pgiMappingJSON)
	ref := e.attach(t, kg, plan)
	var rev int
	if err := e.admin.QueryRowContext(e.ctx, fmt.Sprintf("SELECT decl_rev FROM source_dataset WHERE dataset_no = %d", ref.Datasets["ds_servers"])).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	rows := []string{
		fmt.Sprintf("(%d, %d, 'SV1', '\\x00', ARRAY['SV1','sn1','Zorvane','RK1','on'], %d, 1, 0)", ref.SrcNo, ref.Datasets["ds_servers"], rev),
		fmt.Sprintf("(%d, %d, 'SV2', '\\x00', ARRAY['SV2','sn2','Zorvane','RK1','on'], %d, 2, 1)", ref.SrcNo, ref.Datasets["ds_servers"], rev+5),
		fmt.Sprintf("(%d, %d, 'SV3', '\\x00', '{}', %d, 3, 2)", ref.SrcNo, ref.Datasets["ds_servers"], rev),
		fmt.Sprintf("(%d, %d, 'SV4', '\\x00', ARRAY['SV4','sn4','Zorvane','RK1','on'], %d, 4, 3)", ref.SrcNo, ref.Datasets["ds_servers"], rev),
		fmt.Sprintf("(%d, %d, 'SV5', '\\x00', ARRAY['SV5','sn5','Zorvane','RK1','on'], %d, 5, 0)", ref.SrcNo, ref.Datasets["ds_servers"], rev),
	}
	e.exec(t, "INSERT INTO "+pgiTable(ref, "raw_record")+" (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate) VALUES "+strings.Join(rows, ","))

	first, err := e.st.ReadRawRecords(e.ctx, kg.ID, plan.Source.ID, ingest.RawRecordQuery{Dataset: "ds_servers", Limit: 2, Count: true})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Attached || first.Total != 5 || len(first.Records) != 2 || !first.HasNext || first.Next != "SV2" {
		t.Fatalf("the first page: %+v", first)
	}
	if r := first.Records[0]; r.Key != "SV1" || r.Fate != ingest.FateUsed || !r.Current || len(r.Cells) != 5 || r.Cells[1] != "sn1" {
		t.Fatalf("a record of the current declaration: %+v", r)
	}
	if r := first.Records[1]; r.Fate != ingest.FateProblem || r.Current || len(r.Cells) != 5 {
		t.Fatalf("a record of another declaration is told so: %+v", r)
	}
	var keys []string
	var removed, fates []string
	q := ingest.RawRecordQuery{Dataset: "ds_servers", Limit: 2}
	for pages := 0; ; pages++ {
		page, err := e.st.ReadRawRecords(e.ctx, kg.ID, plan.Source.ID, q)
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != -1 {
			t.Fatalf("a page that was not asked to count says %d", page.Total)
		}
		for _, r := range page.Records {
			keys, fates = append(keys, r.Key), append(fates, r.Fate)
			if r.Cells == nil {
				removed = append(removed, r.Key)
			}
		}
		if !page.HasNext {
			break
		}
		if pages > 5 {
			t.Fatal("the pages do not end")
		}
		q.After, q.HasAfter = page.Next, true
	}
	if strings.Join(keys, ",") != "SV1,SV2,SV3,SV4,SV5" || strings.Join(fates, ",") != "used,problem,filtered,unused,used" || strings.Join(removed, ",") != "SV3" {
		t.Fatalf("every page, no gap and no twice: %v %v removed %v", keys, fates, removed)
	}
	for name, got := range map[string]ingest.RawRecordQuery{"another source": {Dataset: "ds_servers", Limit: 1}, "another dataset": {Dataset: "ds_nothing", Limit: 1}} {
		source := plan.Source.ID
		if name == "another source" {
			source = "src_other"
		}
		page, err := e.st.ReadRawRecords(e.ctx, kg.ID, source, got)
		if err != nil || page.Attached || len(page.Records) != 0 {
			t.Errorf("%s: %v %+v", name, err, page)
		}
	}
	for _, bad := range []ingest.RawRecordQuery{{Dataset: "ds_servers", Limit: 0}, {Dataset: "ds_servers", Limit: ingest.MaxRawPage + 1}, {Limit: 1}} {
		if _, err := e.st.ReadRawRecords(e.ctx, kg.ID, plan.Source.ID, bad); err == nil {
			t.Errorf("a query that cannot be read was served: %+v", bad)
		}
	}
}
