package pgingest

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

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

// unrSteps: servers whose racks are not there (some of them for good), the racks come, a rack is labeled again, a rack gets another key, a
// rack goes, a rack comes with the key a server waits for, a server goes, and a step that changes nothing the waiting servers read.
var unrSteps = []pgiTexts{
	unrTexts(nil, []string{"SV1,s1,K1", "SV2,s2,K1", "SV3,s3,K2", "SV4,s4,K9"}),
	unrTexts([]string{"RA,K1,a", "RB,K2,b"}, []string{"SV1,s1,K1", "SV2,s2,K1", "SV3,s3,K2", "SV4,s4,K9"}),
	unrTexts([]string{"RA,K1,a2", "RB,K2,b"}, []string{"SV1,s1,K1", "SV2,s2,K1", "SV3,s3,K2", "SV4,s4,K9"}),
	unrTexts([]string{"RA,K3,a2", "RB,K2,b"}, []string{"SV1,s1,K1", "SV2,s2,K1", "SV3,s3,K2", "SV4,s4,K9", "SV5,s5,K3"}),
	unrTexts([]string{"RA,K3,a2"}, []string{"SV1,s1,K1", "SV2,s2,K1", "SV3,s3,K2", "SV4,s4,K9", "SV5,s5,K3"}),
	unrTexts([]string{"RA,K3,a2", "RC,K9,c"}, []string{"SV1,s1,K1", "SV2,s2,K1", "SV3,s3,K2", "SV4,s4,K9", "SV5,s5,K3"}),
	unrTexts([]string{"RA,K3,a2", "RC,K9,c"}, []string{"SV1,s1,K1", "SV3,s3,K2", "SV4,s4,K9", "SV5,s5,K3", "SV6,s6,K2"}),
	unrTexts([]string{"RA,K3,a3", "RC,K9,c"}, []string{"SV1,s1,K1", "SV3,s3,K2", "SV4,s4,K9", "SV5,s5,K3", "SV6,s6,K2"}),
}

// unrLegacy puts back what the runs did before ADR-0234 (every reference that is not solved starts a run; every end key a record has or gives
// is read) for the time of a test.
func unrLegacy(t *testing.T) {
	t.Helper()
	was := [3]any{seedWaitingKey, expKeyOldSQL, expKeyNewSQL}
	seedWaitingKey = func(*identRun, string) string { return "" }
	expKeyOldSQL = "WITH " + expRange + ", k AS (SELECT DISTINCT x.def_no, x.lookup_hash FROM r" + expOf("x.def_no, x.lookup_hash", roleTo) +
		"x WHERE x.lookup_hash IS NOT NULL), " + expFresh("fresh", xkKeyOld, "k.def_no, k.lookup_hash", "k") + ", " + expKeys + " " + expAddProducers()
	expKeyNewSQL = "WITH k AS (SELECT DISTINCT e.def_no, e.lookup_hash FROM {end} e WHERE e.rid > $1 AND e.rid <= $2 AND e.side = " + roleTo + "), " +
		expFresh("fresh", xkKeyNew, "k.def_no, k.lookup_hash", "k") + ", " + expKeys + " " + expAddProducers()
	t.Cleanup(func() {
		seedWaitingKey, expKeyOldSQL, expKeyNewSQL = was[0].(func(*identRun, string) string), was[1].(string), was[2].(string)
	})
}

// unrKG is what a step left: the KG, the references and problems the KG keeps (by what they are of, not by the numbers of the links), and
// how many records the identification took of the references that are not solved and the expansion took of the readers of the end keys.
type unrKG struct {
	content, refs, problems string
	seeded, keyRecords      int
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
		seeded: num("identify,counts,seeded"), keyRecords: num("expand,counts,key_records"),
	}
}

// unrRun runs the steps one after another on a KG of its own and gives what each left.
func unrRun(t *testing.T) []unrKG {
	t.Helper()
	s := rdfNew(t, pgiPlan(t, unrSource, unrMapping))
	v := flwServerOf(s, t, "server-a", nil)
	var out []unrKG
	for n, texts := range unrSteps {
		l, res := grdGo(v, t, texts, grdAt(n), nil)
		prkOK(t, fmt.Sprintf("step %d", n), res)
		out = append(out, unrState(s, t, l.No))
	}
	return out
}

// [REQ-1350] [REQ-1351] [REQ-1352]
func TestUnrAReferenceThatWaitsForAnEndKeyIsReadWhenARecordGivesTheKeyAndTheKGIsTheOneEveryReferenceReadMakes(t *testing.T) {
	got := unrRun(t)
	unrLegacy(t)
	want := unrRun(t)
	for n := range unrSteps {
		if got[n].content != want[n].content || got[n].refs != want[n].refs || got[n].problems != want[n].problems {
			t.Errorf("step %d: the KG\n%s\n%s\n%s\nis not the one that every reference that is not solved makes\n%s\n%s\n%s", n,
				got[n].content, got[n].refs, got[n].problems, want[n].content, want[n].refs, want[n].problems)
		}
	}
	// the servers that find their rack by a key a rack gives are linked (SV4 and SV5), the ones that wait for a key nobody gives are not
	links := 0
	for _, line := range strings.Split(got[len(got)-1].content, "\n") {
		if strings.HasPrefix(line, "l ") {
			links++
		}
	}
	if links != 2 {
		t.Errorf("the last step left %d links in the KG\n%s", links, got[len(got)-1].content)
	}
	// the step that labels a rack again gives no key, and the references that wait are not read: not as a starting record, not as a reader
	if g, w := got[2], want[2]; g.seeded != 0 || g.keyRecords != 0 || w.seeded == 0 || w.keyRecords == 0 {
		t.Errorf("a rack that is labeled again: %d starting records and %d readers (before: %d and %d)", g.seeded, g.keyRecords, w.seeded, w.keyRecords)
	}
}
