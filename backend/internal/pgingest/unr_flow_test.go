package pgingest

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The references that wait for the end key of a link, and the end keys that did not change, on a real server (ADR-0234). Every helper here
// starts with unr, so that none meets a name of another test file of this folder; they declare no method.

// unrSource and unrMapping are the world of the links of the racks and the servers (rclSourceA), with a label for a rack that is not the key a
// server finds it by (tag) and not the identity of the rack (rack_id): a label that changes changes no key.
var (
	unrSource  = strings.Replace(rclSourceA, `{"name":"rack_id"},{"name":"tag"}`, `{"name":"rack_id"},{"name":"tag"},{"name":"label"}`, 1)
	unrMapping = strings.Replace(rclMappingA, `{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag"`, `{"attribute":"name","column":"label"},{"attribute":"asset_tag"`, 1)
)

// unrTexts are the datasets of a step: racks as "rack_id,tag,label" and servers as "asset_id,serial,rack_tag".
func unrTexts(racks, servers []string) pgiTexts {
	var sv []string
	for _, s := range servers {
		f := strings.Split(s, ",")
		sv = append(sv, f[0]+",Zorvane,"+f[1]+","+f[2]+",3,on")
	}
	return pgiTexts{"ds_rk": "rack_id,tag,label\n" + idnJoin(racks...), "ds_sv": "asset_id,mfr,serial,rack_tag,pos,flag\n" + idnJoin(sv...), "ds_vm": "uuid\n"}
}

// unrEvent is what a source gave at one time: the texts of the second source (unrCross) when b, else of the first.
type unrEvent struct {
	b     bool
	texts pgiTexts
}

// unrSteps are the runs of two sources that have the same link definition number and the same keys (a link is made of the rows of one source):
// the servers of the first wait for racks of the first, the mounts of the second for racks of the second, so a key one gives must not be taken
// for the one the other waits for. In this order: the servers wait (one for good); the racks of the second come; the racks of the first come;
// a rack of the first is labeled again (no key changes); a rack of the second gets another key (a mount finds it, another loses it) and
// another goes.
var unrSteps = []unrEvent{
	{texts: unrTexts(nil, []string{"SV1,s1,K1", "SV2,s2,K2", "SV3,s3,K9"})},
	{b: true, texts: rclTextsB([]string{"RB1,K1", "RB2,K2"}, []string{"M1,Zorvane,sm1,K1,5", "M2,Zorvane,sm2,K7,6", "M3,Zorvane,sm3,K2,7"})},
	{texts: unrTexts([]string{"RA,K1,a", "RB,K2,b"}, []string{"SV1,s1,K1", "SV2,s2,K2", "SV3,s3,K9"})},
	{texts: unrTexts([]string{"RA,K1,a2", "RB,K2,b"}, []string{"SV1,s1,K1", "SV2,s2,K2", "SV3,s3,K9"})},
	{b: true, texts: rclTextsB([]string{"RB1,K7"}, []string{"M1,Zorvane,sm1,K1,5", "M2,Zorvane,sm2,K7,6", "M3,Zorvane,sm3,K2,7"})},
}

// unrKG is what a step left: the KG, the references and problems the KG keeps (by what they are of, not by the numbers of the links), and
// how many records the identification took of the references that are not solved and the expansion took of the readers of the end keys.
type unrKG struct {
	content, refs, problems string
	// reported is the problems the run counted, by kind (its own and the ones of the other sources)
	reported           string
	seeded, keyRecords int
}

func unrState(s *rdfSetup, t *testing.T, run int64) unrKG {
	t.Helper()
	k := s.ref.KGNo
	num := func(path string) int {
		n, err := strconv.Atoi(grdCounts(s, t, run, path))
		if err != nil {
			t.Fatalf("the count %s of the run %d: %v", path, run, err)
		}
		return n
	}
	return unrKG{
		content: grdContent(s, t),
		refs: s.e.text(t, fmt.Sprintf(`SELECT string_agg(x, E'\n' ORDER BY x) FROM (SELECT d.dataset_id || '/' || r.key || ' ' || r.role || ' ' || r.def_no || ' ' || r.state || ' ' || (r.target_no IS NULL) || ' ' ||
			COALESCE(encode(r.lookup_hash, 'hex'), '') AS x FROM "s_%d".%s r JOIN source_dataset d ON d.dataset_no = r.dataset_no) y`, k, pgschema.TableRecordRef)),
		problems: s.e.text(t, fmt.Sprintf(`SELECT string_agg(x, E'\n' ORDER BY x) FROM (SELECT d.dataset_id || '/' || p.key || ' ' || p.def_no || ' ' || p.kind || ' ' || p.reason AS x
			FROM "s_%d".%s p JOIN source_dataset d ON d.dataset_no = p.dataset_no) y`, k, pgschema.TableRecordProblem)),
		reported: grdCounts(s, t, run, "problems") + " " + grdCounts(s, t, run, "problems_other"),
		seeded:   num("identify,counts,seeded"), keyRecords: num("expand,counts,key_records"),
	}
}

// unrGo runs the texts of a source by its server, with the default sizes (the tests of the flow make pages and chunks of two rows, and a run of
// a few rows then takes many more transactions).
func unrGo(v *flwServer, t *testing.T, texts pgiTexts, n int) int64 {
	t.Helper()
	v.clock.Set(grdAt(n))
	v.sizes = ingest.FlowSizes{}
	l := flwOpen(v, t)
	f := flwFlowOf(v, texts)
	f.Pages = ingest.PageOptions{}
	res, err := f.Run(v.s.e.ctx, l, nil)
	if err != nil {
		t.Fatal(err)
	}
	prkOK(t, fmt.Sprintf("run %d", n), res)
	return l.No
}

// unrRun runs the events one after another on a KG of its own and gives what each left.
func unrRun(t *testing.T, legacy bool) []unrKG {
	t.Helper()
	planA, planB := pgiPlan(t, unrSource, unrMapping), pgiPlan(t, rclSourceB, rclMappingBOwn)
	k := prkNew(t, planA, planB, false)
	k.a.e.st.expTest = &expHook{Legacy: legacy}
	var out []unrKG
	for n, ev := range unrSteps {
		v := k.va
		if ev.b {
			v = k.vb
		}
		out = append(out, unrState(k.a, t, unrGo(v, t, ev.texts, n)))
	}
	return out
}

// [REQ-1350] [REQ-1351] [REQ-1352]
func TestUnrAReferenceThatWaitsForAnEndKeyIsReadWhenARecordGivesTheKeyAndTheKGIsTheOneEveryReferenceReadMakes(t *testing.T) {
	// the two KGs are made at once: the references that are not solved read as ADR-0234 says, and as they were read before
	var got, want []unrKG
	t.Run("worlds", func(t *testing.T) {
		t.Run("new", func(t *testing.T) { t.Parallel(); got = unrRun(t, false) })
		t.Run("legacy", func(t *testing.T) { t.Parallel(); want = unrRun(t, true) })
	})
	if len(got) != len(unrSteps) || len(want) != len(unrSteps) {
		t.Fatalf("%d and %d runs", len(got), len(want))
	}
	for n := range got {
		g, w := got[n], want[n]
		if g.content != w.content || g.refs != w.refs || g.problems != w.problems || g.reported != w.reported {
			t.Errorf("step %d: the KG\n%s\n%s\n%s\n%s\nis not the one that every reference that is not solved makes\n%s\n%s\n%s\n%s", n, g.content, g.refs, g.problems, g.reported, w.content, w.refs, w.problems, w.reported)
		}
	}
	// the references that find a key somebody of their source gives are linked, the ones that wait for a key nobody gives are not
	links := 0
	for _, line := range strings.Split(got[len(got)-1].content, "\n") {
		if strings.HasPrefix(line, "l ") {
			links++
		}
	}
	if links != 4 {
		t.Errorf("the last step left %d links in the KG\n%s", links, got[len(got)-1].content)
	}
	// the step that labels a rack again gives no key, and the references that wait are not read: not as a starting record, not as a reader
	if g, w := got[3], want[3]; g.seeded != 0 || g.keyRecords != 0 || w.seeded == 0 || w.keyRecords == 0 {
		t.Errorf("a rack that is labeled again: %d starting records and %d readers (before: %d and %d)", g.seeded, g.keyRecords, w.seeded, w.keyRecords)
	}
}
