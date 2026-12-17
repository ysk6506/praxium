package pgingest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-1828]
// A record of a dataset that nothing of the mapping reads is unused for good, so a run that reads it again with the same row finds it the same, not
// changed; the record of a dataset that a feed reads, kept unused, is still read again as changed (so that what could not be found for it is looked for).
func TestUnrARecordOfADatasetNothingReadsIsTheSameWhenItsRowIs(t *testing.T) {
	// the mapping without the feed of the VMs: nothing reads ds_vms
	start := strings.Index(pgiMappingJSON, ` {"id":"f_vm"`)
	end := strings.Index(pgiMappingJSON, "],\n\"links\"")
	if start < 0 || end < 0 {
		t.Fatal("the mapping of the helpers is not as the test expects")
	}
	mapping := pgiMappingJSON[:start-2] + pgiMappingJSON[end:] // drops the comma before the feed too
	e, kg := pgiOpenKG(t)
	plan := pgiPlan(t, pgiSourceJSON, mapping)
	if plan.Consumes("ds_vms") || !plan.Consumes("ds_servers") || !plan.Consumes("ds_places") {
		t.Fatal("what the plan says it reads")
	}
	ref := e.attach(t, kg, plan)
	first := e.open(t, kg, plan.Source.ID, "server-a")
	pgiReceive(t, e, plan, ref, first, pgiAll(), ingest.PageOptions{})
	// what a run that was applied leaves: every record used, but those of ds_vms and one of ds_servers, which stay unused
	e.exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate)
		SELECT src_no, dataset_no, key, raw_hash, fields, 0, 1, CASE WHEN dataset_no = $1 OR key = 'SV1' THEN $2 ELSE 0 END FROM %s`,
		pgiTable(ref, pgschema.TableRawRecord), pgiTable(ref, pgschema.TableStageRecord)), ref.Datasets["ds_vms"], pgschema.FateUnused)
	if err := e.st.EndRun(e.ctx, first, ingest.RunEnd{Stage: ingest.RunCanceled}); err != nil {
		t.Fatal(err)
	}
	second := e.open(t, kg, plan.Source.ID, "server-a")
	pgiReceive(t, e, plan, ref, second, pgiAll(), ingest.PageOptions{})
	rec := pgiTable(ref, pgschema.TableStageRecord)
	got := e.text(t, fmt.Sprintf(`SELECT string_agg(key || '=' || change_kind, ' ' ORDER BY dataset_no, key) FROM %s WHERE key IN ('u-1', 'u-2', 'SV1', 'SV2')`, rec))
	if want := fmt.Sprintf("SV1=%d SV2=%d u-1=%d u-2=%d", pgschema.ReceiveChanged, pgschema.ReceiveSame, pgschema.ReceiveSame, pgschema.ReceiveSame); got != want {
		t.Errorf("what the receiving found:\n got %s\nwant %s", got, want)
	}
}
