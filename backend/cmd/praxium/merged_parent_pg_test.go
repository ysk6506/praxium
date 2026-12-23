package main

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The end to end test of the children of merged parents on PostgreSQL (ADR-0263): two sources report one server under two keys, a third source reports the processors and the
// deployments that stand on it, keyed by the server, a person decides the two servers are one thing, and the third source is read again after its definition changed. Every helper
// the tests add starts with mpr. The sources, their rows and the names are made up and nothing reaches past the loopback.

const (
	mprServerKey = `{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}]}`
	mprUUIDKey   = `{"components":[{"property":"system_uuid","column":"uuid"}]}`
	mprImageKey  = `{"components":[{"property":"digest","column":"digest"}]}`
)

// mprShape says which of the datasets of src_c a test has: the processors that name their server by the system uuid (u) and the deployments (deps). A dataset with no row is a
// capture that is not complete, so a test that has no rows for one leaves it out.
type mprShape struct{ u, deps bool }

var (
	mprChildren = mprShape{deps: true}
	mprKeyClash = mprShape{u: true}
)

// mprSource is the definition of src_c for the fake source on the loopback that answers at the host.
func mprSource(host string, sh mprShape) string {
	sets := []string{
		`{"id":"ds_images","request":{"path":"/images"},"response_format":"json_lines","natural_key":["image_id"],"columns":[{"name":"image_id"},{"name":"digest"}]}`,
		`{"id":"ds_cpus","request":{"path":"/cpus"},"response_format":"json_lines","natural_key":["cpu_id"],"columns":[{"name":"cpu_id"},{"name":"mfr"},{"name":"serial"},{"name":"socket"},{"name":"vendor"}]}`,
	}
	if sh.u {
		sets = append(sets, `{"id":"ds_cpus_u","request":{"path":"/cpus_u"},"response_format":"json_lines","natural_key":["cpu_id"],"columns":[{"name":"cpu_id"},{"name":"uuid"},{"name":"socket"}]}`)
	}
	if sh.deps {
		sets = append(sets, `{"id":"ds_deps","request":{"path":"/deps"},"response_format":"json_lines","natural_key":["dep_id"],"columns":[{"name":"dep_id"},{"name":"digest"},{"name":"mfr"},{"name":"serial"},{"name":"strat"}]}`)
	}
	return `{"version":1,"id":"src_c","adapter":"http","connection":{"base_url":"http://` + host + `/v1","auth":{"kind":"bearer","credential":{"secret_id":"sec_c"}}},"datasets":[` + strings.Join(sets, ",") + `]}`
}

// mprMapping is the mapping of src_c: the images, the processors (keyed by the server and the socket), the processors that name their server by the system uuid and the
// deployments (keyed by the image, the server and the name). v is the version: the second has a value more for the processors and for the deployments, which changes
// the definitions and nothing else.
func mprMapping(v int, sh mprShape) string {
	cpuExtra, depExtra := "", ""
	if v >= 2 {
		cpuExtra, depExtra = `,{"attribute":"manufacturer","column":"vendor"}`, `,{"attribute":"strategy","column":"strat"}`
	}
	ctx := func(link, typ, key string) string {
		return `{"context":"` + link + `","parent":{"object_type":"` + typ + `","identity":` + key + `}}`
	}
	feed := func(id, ds, typ, name, extra string, identity ...string) string {
		return `{"id":"` + id + `","dataset":"` + ds + `","object_type":"` + typ + `","creates_objects":true,"basis":"declared",` +
			`"attributes":[{"attribute":"name","column":"` + name + `"}` + extra + `],"identity":[{"components":[` + strings.Join(identity, ",") + `],"priority":1}]}`
	}
	feeds := []string{
		feed("f_image", "ds_images", "ContainerImage", "image_id", "", `{"property":"digest","column":"digest"}`),
		feed("f_cpu", "ds_cpus", "Cpu", "cpu_id", cpuExtra, ctx("PART_OF", "PhysicalServer", mprServerKey), `{"property":"socket_id","column":"socket"}`),
	}
	if sh.u {
		feeds = append(feeds, feed("f_cpu_u", "ds_cpus_u", "Cpu", "cpu_id", "", ctx("PART_OF", "PhysicalServer", mprUUIDKey), `{"property":"socket_id","column":"socket"}`))
	}
	if sh.deps {
		feeds = append(feeds, feed("f_dep", "ds_deps", "SoftwareDeployment", "dep_id", depExtra, ctx("DEPLOYS", "ContainerImage", mprImageKey), ctx("RUNS_ON", "PhysicalServer", mprServerKey),
			`{"property":"name","column":"dep_id"}`))
	}
	return impMapping("src_c", feeds...)
}

// mprUp starts the server with the three sources. The servers of src_a and src_b are one chassis (one management address), and src_c has two processors and a deployment
// that stand on it by the key of src_a.
func mprUp(t *testing.T, sh mprShape) *splServer {
	t.Helper()
	s := splStartWith(t, func(b *splAPI) (string, string) {
		return fmt.Sprintf(splSourceB, "http://"+b.hostPort()+"/v1", ""), impMapping("src_b", fmt.Sprintf(splFeedB, ""))
	}, func(c *splAPI) (string, string) {
		return mprSource(c.hostPort(), sh), mprMapping(1, sh)
	})
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"))
	s.c.set("/images", `{"image_id":"im-1","digest":"sha256:0001"}`)
	s.c.set("/cpus", `{"cpu_id":"c-1","mfr":"Acme","serial":"SN-1","socket":"0","vendor":"Acme"}`, `{"cpu_id":"c-2","mfr":"Acme","serial":"SN-1","socket":"1","vendor":"Acme"}`)
	s.c.set("/deps", `{"dep_id":"d-1","digest":"sha256:0001","mfr":"Acme","serial":"SN-1","strat":"rolling"}`, `{"dep_id":"d-2","digest":"sha256:0001","mfr":"Acme","serial":"SN-1","strat":"recreate"}`)
	return s
}

// mprRedefine puts the mapping of src_c in the definitions and asks the server to follow, as the one person of the server does.
func (s *splServer) mprRedefine(t *testing.T, mapping string, sh mprShape) {
	t.Helper()
	if code, out, errOut := impImport(t, s.r.e.w, s.r.e.dataDir, mprSource(s.c.hostPort(), sh), mapping); code != exitOK {
		t.Fatalf("import: %d %s%s", code, out, errOut)
	}
	if a := s.splCall(t, http.MethodPost, "/v1/definitions:reload", splKeyOf("reload"), ""); a.status != http.StatusOK {
		t.Fatalf("the reload: %d %s", a.status, a.text)
	}
}

// mprSchema is the storage schema of the KG.
func (s *splServer) mprSchema(t *testing.T) string {
	t.Helper()
	var no int64
	if err := s.db.QueryRow(`SELECT kg_no FROM kg_catalog WHERE name = 'main'`).Scan(&no); err != nil {
		t.Fatal(err)
	}
	return pgschema.SchemaName(no)
}

// mprParents says, for each live child of src_c by its name, the ids of the objects it is linked to (the links of its key), sorted. A child with no link is an orphan.
func (s *splServer) mprParents(t *testing.T) map[string]string {
	t.Helper()
	schema := s.mprSchema(t)
	rows, err := s.db.Query(`SELECT o.name, COALESCE(string_agg(p.ref, ',' ORDER BY p.ref), '') FROM ` + pgschema.Qualified(schema, pgschema.TableObject) + ` o
		LEFT JOIN ` + pgschema.Qualified(schema, pgschema.TableLink) + ` l ON l.src = o.obj_no LEFT JOIN ` + pgschema.Qualified(schema, pgschema.TableObject) + ` p ON p.obj_no = l.dst
		WHERE o.retired_seq IS NULL AND (o.name LIKE 'c-%' OR o.name LIKE 'u-%' OR o.name LIKE 'd-%') GROUP BY o.obj_no, o.name`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var name, parents string
		if err := rows.Scan(&name, &parents); err != nil {
			t.Fatal(err)
		}
		out[name] = parents
	}
	return out
}

// mprLines are the lines of the index of the children of src_c (by the name of the object), as "type/context/signature>name", sorted.
func (s *splServer) mprLines(t *testing.T) []string {
	t.Helper()
	schema := s.mprSchema(t)
	rows, err := s.db.Query(`SELECT k.type_no, k.ctx_no, encode(k.sig_hash, 'hex'), o.name FROM ` + pgschema.Qualified(schema, pgschema.TableObjectKey) + ` k JOIN ` + pgschema.Qualified(schema, pgschema.TableObject) + ` o ON o.obj_no = k.obj_no
		WHERE o.name LIKE 'c-%' OR o.name LIKE 'u-%' OR o.name LIKE 'd-%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var typ int
		var ctx int64
		var sig, name string
		if err := rows.Scan(&typ, &ctx, &sig, &name); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d/%d/%s>%s", typ, ctx, sig, name))
	}
	sort.Strings(out)
	return out
}

// mprHolds says the children are the ones that were made (so many of each type) and that none is an orphan, and that each stands on the parents it is wanted to.
func (s *splServer) mprHolds(t *testing.T, what string, cpus, deps int, parents map[string]string) {
	t.Helper()
	if n := s.splCount(t, "Cpu"); n != cpus {
		t.Errorf("%s: the KG has %d processors, wanted %d", what, n, cpus)
	}
	if n := s.splCount(t, "SoftwareDeployment"); n != deps {
		t.Errorf("%s: the KG has %d deployments, wanted %d", what, n, deps)
	}
	got := s.mprParents(t)
	for name, want := range parents {
		if got[name] != want {
			t.Errorf("%s: %s stands on %q, wanted %q", what, name, got[name], want)
		}
	}
	for name, p := range got {
		if p == "" {
			t.Errorf("%s: %s has no parent: it is an orphan", what, name)
		}
	}
}

// Two servers of two sources are one chassis and a person decides so; a third source that names the server by the key of the absorbed one is read again after its definition
// changed. The processors (a key of one context) and the deployments (a key of two) are found where they were: no object is made again, none is left with no parent, and each
// stands on the survivor (ADR-0263).
//
// [REQ-1988] [REQ-1989]
func TestMprTheChildrenOfAMergedServerAreFoundAgainWhenTheDefinitionOfTheirSourceChanges(t *testing.T) {
	s := mprUp(t, mprChildren)
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idA, idB := ids["a-1"], ids["b-1"]
	if len(ids) != 2 || idA == "" || idB == "" {
		t.Fatalf("the servers: %v", ids)
	}
	s.splRunClean(t, "src_c")
	s.mprHolds(t, "before the merge", 2, 2, map[string]string{"c-1": idA, "c-2": idA})
	s.splDecide(t, s.splCandidate(t, idA, idB), "same", idB)
	s.splApplied(t, "merge", 1)
	s.splRunClean(t, "src_c")
	s.mprHolds(t, "a run of the same definitions after the merge", 2, 2, map[string]string{"c-1": idB, "c-2": idB})
	s.mprRedefine(t, mprMapping(2, mprChildren), mprChildren)
	s.splRunClean(t, "src_c", "source_conflict")
	s.mprHolds(t, "a run of the changed definitions after the merge", 2, 2, map[string]string{"c-1": idB, "c-2": idB})
	if p := s.mprParents(t)["d-1"]; !strings.Contains(p, idB) || strings.Contains(p, idA) {
		t.Errorf("the deployment stands on %q, wanted the survivor %s and its image", p, idB)
	}
}

// The merge is split and the third source is read again: the processors and the deployments stand on the server they were read for, nothing is made again, and the index holds
// the lines it held before the merge.
//
// [REQ-1988] [REQ-1989]
func TestMprAMergeThenASplitThenAReadGivesWhatTheKgHadBeforeTheMerge(t *testing.T) {
	s := mprUp(t, mprChildren)
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idA, idB := ids["a-1"], ids["b-1"]
	s.splRunClean(t, "src_c")
	before, parents := s.mprLines(t), s.mprParents(t)
	if len(before) != 4 { // two processors and two deployments
		t.Fatalf("the index has the lines %v before the merge, wanted one for each of the 4 children", before)
	}
	s.splDecide(t, s.splCandidate(t, idA, idB), "same", idB)
	s.splApplied(t, "merge", 1)
	if during := s.mprLines(t); len(during) <= len(before) {
		t.Errorf("the merge made no line for the children: %v", during)
	}
	s.splRevert(t, idA)
	s.splApplied(t, "split", 1)
	if after := s.mprLines(t); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Errorf("the index after the split is not the one before the merge:\n%s\nwas\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
	s.mprRedefine(t, mprMapping(2, mprChildren), mprChildren)
	s.splRunClean(t, "src_c", "source_conflict")
	s.mprHolds(t, "a run after the split", 2, 2, nil)
	for name, want := range parents {
		if got := s.mprParents(t)[name]; got != want {
			t.Errorf("after the split %s stands on %q, was on %q before the merge", name, got, want)
		}
	}
}

// A processor of the first socket is read for each of the two servers (one by the key of the first, one by the system uuid of the second). The merge of the servers finds the two
// have one key under the survivor, so they are one thing as their key says and as a build from nothing would make them: they are merged with their parents, the identity history
// says it was for the merge of the parents, a run makes no other processor, and a split of the servers gives the two processors back.
//
// [REQ-1988] [REQ-2016]
func TestMprTwoChildrenOfOneKeyUnderTheMergedServersAreMergedAndASplitGivesThemBack(t *testing.T) {
	s := mprUp(t, mprKeyClash)
	s.c.set("/cpus", `{"cpu_id":"c-1","mfr":"Acme","serial":"SN-1","socket":"0","vendor":"Acme"}`)
	s.c.set("/cpus_u", `{"cpu_id":"u-1","uuid":"uuid-1","socket":"0"}`)
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idA, idB := ids["a-1"], ids["b-1"]
	s.splRunClean(t, "src_c")
	cpus := s.splList(t, "Cpu")
	if len(cpus) != 2 || cpus["c-1"] == "" || cpus["u-1"] == "" {
		t.Fatalf("the processors: %v", cpus)
	}
	parents := s.mprParents(t)
	s.splDecide(t, s.splCandidate(t, idA, idB), "same", idB)
	s.splApplied(t, "merge", 1)
	s.splAppliedOf(t, "Cpu", "merge", 2) // the merge of the servers made the first event, the one of the processors the second
	events := s.splCall(t, http.MethodGet, "/v1/kgs/main/identity-events", "", "")
	if !strings.Contains(events.text, `"cause":"parent_merge"`) {
		t.Errorf("no event says it was for the merge of the parents: %s", events.text)
	}
	s.splRunClean(t, "src_c", "source_conflict") // the two records of the one processor name it differently
	if n := s.splCount(t, "Cpu"); n != 1 {
		t.Errorf("the KG has %d processors after the servers were merged, wanted 1", n)
	}
	s.splRevert(t, idA)
	s.splApplied(t, "split", 1)
	if n := s.splCount(t, "Cpu"); n != 2 {
		t.Errorf("the KG has %d processors after the servers were split, wanted 2", n)
	}
	for name, want := range parents {
		if got := s.mprParents(t)[name]; got != want {
			t.Errorf("after the split %s stands on %q, was on %q before the merge", name, got, want)
		}
	}
}

// mprReport starts a run of src_c the way the mode says (auto, or after_review which waits for a person) and gives what its report counts when the run is over or waits.
func (s *splServer) mprReport(t *testing.T, mode string) string {
	t.Helper()
	a := s.splCall(t, http.MethodPost, "/v1/sync-runs", splKeyOf("run"), `{"kg":"main","source_id":"src_c","accept":["first_apply"],"apply":"`+mode+`"}`)
	id := irwRunID(t, a)
	var done irwAnswer
	for i := 0; i < 300; i++ {
		done = s.splCall(t, http.MethodGet, "/v1/sync-runs/"+id, "", "")
		if st, _ := irwAt(done.doc, "data", "stage").(string); st == "awaiting_confirmation" || st == "succeeded" || st == "failed" || st == "canceled" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Sprint(irwAt(done.doc, "data", "report", "identify"), irwAt(done.doc, "data", "report", "problems"), irwAt(done.doc, "data", "report", "waiting"), irwAt(done.doc, "data", "report", "waiting_sources"))
}

// A run that waits for its review counts what the run that is applied at once counts: the rows that wait and the rows that are not solved are the rows of the source whose parent is
// not there, and not the rows whose parent the same run makes (ADR-0263). Once with the sources of the servers collected, and once with them not collected.
//
// [REQ-1987]
func TestMprTheReportOfARunThatWaitsForItsReviewCountsWhatTheRunAppliedAtOnceCounts(t *testing.T) {
	for _, collected := range []bool{true, false} {
		got := map[string]string{}
		for _, mode := range []string{"auto", "after_review"} {
			s := mprUp(t, mprChildren)
			s.c.set("/cpus", `{"cpu_id":"c-1","mfr":"Acme","serial":"SN-1","socket":"0","vendor":"Acme"}`, `{"cpu_id":"c-9","mfr":"Acme","serial":"NOPE","socket":"0","vendor":"Acme"}`)
			s.c.set("/deps", `{"dep_id":"d-1","digest":"sha256:0001","mfr":"Acme","serial":"SN-1","strat":"a"}`, `{"dep_id":"d-2","digest":"sha256:0001","mfr":"Acme","serial":"SN-1","strat":"b"}`,
				`{"dep_id":"d-3","digest":"sha256:0001","mfr":"Acme","serial":"SN-2","strat":"c"}`)
			if collected {
				s.splRun(t, "src_a")
				s.splRun(t, "src_b")
			}
			got[mode] = s.mprReport(t, mode)
		}
		if got["auto"] != got["after_review"] {
			t.Errorf("the sources of the servers collected: %v: the run applied at once counts\n%s\nand the run that waits for its review\n%s", collected, got["auto"], got["after_review"])
		}
		want := "map[bound:4 dropped:0 left:0 lost_claims:0 new_keys:4 new_objects:4 unresolved:2 unsettled:0]"
		if collected && !strings.HasPrefix(got["auto"], want) {
			t.Errorf("the run counts %s, wanted it to start with %s (one processor and one deployment have no server)", got["auto"], want)
		}
	}
}
