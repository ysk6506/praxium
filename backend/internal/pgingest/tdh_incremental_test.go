package pgingest

import (
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// An incremental source whose declaration changes only in a transform reads whole at the next run (ADR-0251, ADR-0237). Every helper starts with tdh.

// tdhPlan is the source of the incremental tests with the transform of its serial column.
func tdhPlan(t *testing.T, transform string) *ingest.Plan {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(incSourceJSON, `{"name":"serial"}`, `{"name":"serial","transform":`+transform+`}`, 1)
	src, err := ingest.ParseAdapterSource(strings.NewReader(doc))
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

// [REQ-1822]
// The cells of the records kept for an incremental dataset hold what the transform of a column made of the text, so when the transform is another the
// dataset's revision of the declaration goes up and the next run reads whole whatever the cursor says, and the one after reads after the cursor again.
func TestTdhAnIncrementalSourceReadsWholeWhenOnlyATransformChanges(t *testing.T) {
	lower := tdhPlan(t, `["lower"]`)
	s := rdfNew(t, lower)
	rd := &incSource{rows: map[string][2]string{"SV1": {"sn1", "2031-01-01T00:00:01Z"}, "SV2": {"sn2", "2031-01-01T00:00:02Z"}}}
	rev := func() string {
		return s.e.text(t, `SELECT decl_rev FROM source_dataset WHERE src_no = $1 AND dataset_id = 'ds_sv'`, s.ref.SrcNo)
	}
	server := func(plan *ingest.Plan) *flwServer {
		return flwServerOf(s, t, "server-a", map[int64]*ingest.Plan{s.ref.SrcNo: plan})
	}

	v := server(lower)
	if d := incRun(v, t, rd, ingest.RunKindIncremental, rdfT0).Report.Datasets[0]; d.Read != ingest.ReadFull {
		t.Fatalf("the first run: %+v", d)
	}
	if d := incRun(v, t, rd, ingest.RunKindIncremental, rdfT0.Add(time.Hour)).Report.Datasets[0]; d.Read != ingest.ReadSince || rev() != "0" {
		t.Fatalf("the same declaration reads after the cursor and keeps its revision %s: %+v", rev(), d)
	}

	upper := server(tdhPlan(t, `["upper"]`))
	if d := incRun(upper, t, rd, ingest.RunKindIncremental, rdfT0.Add(2*time.Hour)).Report.Datasets[0]; d.Read != ingest.ReadFull || d.Coverage != "complete" || d.Records != 2 || rev() != "1" {
		t.Fatalf("only a transform changed: the dataset is read whole, at revision %s: %+v", rev(), d)
	}
	if d := incRun(upper, t, rd, ingest.RunKindIncremental, rdfT0.Add(3*time.Hour)).Report.Datasets[0]; d.Read != ingest.ReadSince || rev() != "1" {
		t.Fatalf("and after that after the cursor again, at revision %s: %+v", rev(), d)
	}
}
