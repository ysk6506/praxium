package pgingest

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What a run makes of records that move from one object to another (ADR-0266, expand_moves.go). The identification does not yet give the ids by which records move
// between objects that are there, so the tests give its result themselves: they rewrite what it left of the run (calc_ref, calc_bind, calc_object, calc_newkey) before
// the expansion reads it, and then the run goes on as it does. Every helper and type starts with mv.

const mvSource = `{"id":"src_mv","name":"mv","adapter":"file","datasets":[
 {"id":"ds_r","parser":"csv","natural_key":["tag"],"columns":[{"name":"tag"}]},
 {"id":"ds_s","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"tag"},{"name":"rack"},{"name":"note"}]},
 {"id":"ds_c","parser":"csv","natural_key":["cpu_id"],"columns":[{"name":"cpu_id"},{"name":"manufacturer"},{"name":"serial"},{"name":"socket"},{"name":"note"}]}]}`

// mvMapping is servers that stand in racks, with their processors, each identified in its server by the socket.
const mvMapping = `{"feeds":[
 {"id":"f_r","dataset":"ds_r","object_type":"Rack","creates_objects":true,"basis":"declared","attributes":[{"attribute":"name","column":"tag"}],
  "identity":[{"components":[{"property":"asset_tag","column":"tag"}],"priority":1}]},
 {"id":"f_s","dataset":"ds_s","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_c","dataset":"ds_c","object_type":"Cpu","creates_objects":true,"basis":"observed","attributes":[{"attribute":"name","column":"cpu_id"}],
  "identity":[{"components":[{"context":"PART_OF","parent":{"object_type":"PhysicalServer","identity":{"components":[{"property":"manufacturer","column":"manufacturer"},
   {"property":"serial_number","column":"serial"}]}}},{"property":"socket_id","column":"socket"}],"priority":1}]}],
 "links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_s","columns":["rack"]},"to":{"feed":"f_r","columns":["tag"]},"condition":"same_key","basis":"declared"}]}`

// mvWorld is the rows of the datasets: a server is "asset_id,serial,tag,rack" and a processor "cpu_id,serial,socket"; note is what a run changes so that
// every record that is named is a record of it.
type mvWorld struct {
	racks, servers, cpus []string
	note                 string
}

func (w mvWorld) texts() pgiTexts {
	var servers, cpus []string
	for _, r := range w.servers {
		f := strings.Split(r, ",")
		servers = append(servers, strings.Join([]string{f[0], f[1], "Zorvane", f[2], f[3], w.note}, ","))
	}
	for _, r := range w.cpus {
		f := strings.Split(r, ",")
		cpus = append(cpus, strings.Join([]string{f[0], "Zorvane", f[1], f[2], w.note}, ","))
	}
	return pgiTexts{"ds_r": "tag\n" + idnJoin(w.racks...), "ds_s": "asset_id,serial,manufacturer,tag,rack,note\n" + idnJoin(servers...),
		"ds_c": "cpu_id,manufacturer,serial,socket,note\n" + idnJoin(cpus...)}
}

// mvKG is a KG and the server that runs on it.
type mvKG struct {
	s    *rdfSetup
	v    *flwServer
	runs int
	// no is the objects by the name they were first seen with, which a test names them by.
	no map[string]int64
}

func mvNew(t *testing.T, w mvWorld) *mvKG {
	t.Helper()
	s := rdfNew(t, pgiPlan(t, mvSource, mvMapping))
	k := &mvKG{s: s, v: flwServerOf(s, t, "server-a", nil), no: map[string]int64{}}
	// a row of the difference for each chunk of the apply, so that the two rows of a line that moves are never written together
	k.v.sizes.ChunkRows = 1
	k.run(t, w, nil)
	for _, line := range k.list(t, `SELECT name || '=' || obj_no FROM {k}.object`) {
		name, no, _ := strings.Cut(line, "=")
		k.no[name], _ = strconv.ParseInt(no, 10, 64)
	}
	return k
}

func (k *mvKG) q(query string) string {
	return strings.ReplaceAll(query, "{k}", fmt.Sprintf(`"s_%d"`, k.s.ref.KGNo))
}

func (k *mvKG) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	k.s.e.exec(t, k.q(query), args...)
}

func (k *mvKG) list(t *testing.T, query string) []string {
	t.Helper()
	return expList(k.s.e, t, k.q(query))
}

// mvStore is the store of a run whose identification is rewritten before the expansion reads it.
type mvStore struct {
	*Store
	tell func(no int64)
}

func (m *mvStore) BeginExpand(ctx context.Context, l ingest.RunLease, start ingest.ExpandStart) error {
	if m.tell != nil {
		m.tell(l.No)
	}
	return m.Store.BeginExpand(ctx, l, start)
}

// run runs the world to its end; tell rewrites what the identification made.
func (k *mvKG) run(t *testing.T, w mvWorld, tell func(no int64)) {
	t.Helper()
	k.runTexts(t, w.texts(), tell)
}

func (k *mvKG) runTexts(t *testing.T, texts pgiTexts, tell func(no int64)) {
	t.Helper()
	k.runs++
	k.v.clock.Set(rdfT0.Add(time.Duration(k.runs) * 72 * time.Hour))
	l := flwOpen(k.v, t)
	f := flwFlowOf(k.v, texts)
	f.Store = &mvStore{Store: k.s.e.st, tell: tell}
	res, err := f.Run(k.s.e.ctx, l, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run %d ended at %+v: %v", k.runs, res, err)
	}
	flwHead(k.v, t)
}

// bind says the record of the run is bound to the object named, by its feed: what the identification would have written of it. from is the object a merge
// brought it from, which the copy of its keys keeps (0 for none).
func (k *mvKG) bind(t *testing.T, dataset, key, to string, from int64) {
	t.Helper()
	rid := fmt.Sprintf(`(SELECT c.rid FROM {k}.calc_record c JOIN source_dataset d ON d.dataset_no = c.dataset_no WHERE d.dataset_id = '%s' AND c.key = '%s')`, dataset, key)
	if n := k.s.e.count(t, k.q(`SELECT count(*) FROM {k}.calc_ref WHERE role = 1 AND rid = `+rid)); n != 1 {
		t.Fatalf("the record %s/%s has %d references of its own in the run", dataset, key, n)
	}
	k.exec(t, `UPDATE {k}.calc_ref SET target_no = $1 WHERE role = 1 AND rid = `+rid, k.no[to])
	k.exec(t, `UPDATE {k}.calc_bind SET obj_no = $1 WHERE rid = `+rid, k.no[to])
	k.exec(t, `INSERT INTO {k}.calc_object (obj_no, why) VALUES ($1, 1) ON CONFLICT DO NOTHING`, k.no[to])
	if from != 0 {
		k.exec(t, `INSERT INTO {k}.calc_memory (rid, feed_no, before_no) SELECT r.rid, r.def_no, $1 FROM {k}.calc_ref r WHERE r.role = 1 AND r.rid = `+rid+
			` ON CONFLICT (rid, feed_no) DO UPDATE SET before_no = excluded.before_no`, from)
	}
}

// give says the lines of the keys of the records named (of the object that has them now) are the object's named: under the parent ctx names (0 for the line's own).
func (k *mvKG) give(t *testing.T, to, ctx string, dataset string, keys ...string) {
	t.Helper()
	parent := "o.ctx_no"
	if ctx != "" {
		parent = strconv.FormatInt(k.no[ctx], 10)
	}
	for _, key := range keys {
		n := k.s.e.count(t, k.q(fmt.Sprintf(`WITH x AS (INSERT INTO {k}.calc_newkey (type_no, ctx_no, sig_hash, obj_no, round_no) SELECT DISTINCT o.type_no, %s, o.sig_hash, %d::bigint, 1
			FROM {k}.record_key y JOIN source_dataset d ON d.dataset_no = y.dataset_no JOIN {k}.object_key o ON o.type_no = y.type_no AND o.sig_hash = y.sig_hash AND o.ctx_no = y.ctx_no
			WHERE d.dataset_id = '%s' AND y.key = '%s' ON CONFLICT (type_no, ctx_no, sig_hash) DO UPDATE SET obj_no = excluded.obj_no RETURNING 1) SELECT count(*) FROM x`,
			parent, k.no[to], dataset, key)))
		if n == 0 {
			t.Fatalf("the record %s/%s has no line to give", dataset, key)
		}
	}
}

// name is the SQL of the name a test knows the object of the number column by.
func (k *mvKG) name(column string) string {
	var cases []string
	for name, no := range k.no {
		cases = append(cases, fmt.Sprintf("WHEN %d THEN '%s'", no, name))
	}
	slices.Sort(cases)
	return "(CASE " + column + " " + strings.Join(cases, " ") + " WHEN 0 THEN '-' ELSE '?' END)"
}

// joined is the texts n that the rest of a query gives, in order.
func (k *mvKG) joined(t *testing.T, query string) string {
	t.Helper()
	return strings.Join(k.list(t, `SELECT n FROM (SELECT `+query+`) x ORDER BY n COLLATE "C"`), " ")
}

func (k *mvKG) open(t *testing.T) string {
	t.Helper()
	return k.joined(t, k.name("obj_no")+` AS n FROM {k}.object WHERE retired_seq IS NULL`)
}

// events is the identity events as "kind retired>into cause", with the links the map has.
func (k *mvKG) events(t *testing.T) []string {
	t.Helper()
	return k.list(t, `SELECT e.event_kind || ' ' || `+k.name("e.retired_obj_no")+` || '>' || `+k.name("e.into_obj_no")+` || ' ' || e.cause || ' ' || jsonb_array_length(e.link_ref_map)
		FROM {k}.identity_event e ORDER BY 1`)
}

// lines is the lines of the index as "object(parent)".
func (k *mvKG) lines(t *testing.T) string {
	t.Helper()
	return k.joined(t, k.name("obj_no")+` || '(' || `+k.name("ctx_no")+` || ')' AS n FROM {k}.object_key`)
}

// links is the links of the KG as "from>to".
func (k *mvKG) links(t *testing.T) string {
	t.Helper()
	return k.joined(t, k.name("src")+` || '>' || `+k.name("dst")+` AS n FROM {k}.link`)
}

// attrs is the values of the object named, and its name.
func (k *mvKG) attrs(t *testing.T, name string) string {
	t.Helper()
	snap, err := k.s.e.pst.Snapshot(k.s.e.ctx, graph.ReadPoint{KG: k.s.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	id, err := kernel.ParseID[graph.ObjectKind](k.s.e.text(t, k.q(`SELECT ref FROM {k}.object WHERE obj_no = $1`), k.no[name]))
	if err != nil {
		t.Fatal(err)
	}
	row, ok, err := snap.Object(k.s.e.ctx, id)
	if err != nil || !ok {
		t.Fatalf("the object %s: %v %v", name, ok, err)
	}
	var values []string
	for _, a := range row.Attrs {
		values = append(values, fmt.Sprint(a.Value))
	}
	slices.Sort(values)
	return row.Name + " " + strings.Join(values, " ")
}

// parents is the parents the copy of the keys keeps for the processors, as "key:parent".
func (k *mvKG) parents(t *testing.T) string {
	t.Helper()
	return strings.Join(k.list(t, `SELECT y.key || ':' || `+k.name("y.ctx_no")+` FROM {k}.record_key y JOIN source_dataset d ON d.dataset_no = y.dataset_no
		WHERE d.dataset_id = 'ds_c' ORDER BY y.key COLLATE "C"`), " ")
}

func mvWant(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// mvTwo is two servers, the second in a rack and with two processors, one of which is in the socket the processor of the first is in.
func mvTwo() mvWorld {
	return mvWorld{racks: []string{"R"}, servers: []string{"A,sn1,,", "B,sn2,tb,R"}, cpus: []string{"cA,sn1,0", "cB,sn2,0", "cB2,sn2,1"}, note: "1"}
}

// merge is the result of an identification that made one object of the two servers: B's record and keys are A's, the processor of B in the socket of A's is that
// one, and the other stands under A.
func (k *mvKG) merge(t *testing.T) {
	t.Helper()
	k.bind(t, "ds_s", "B", "A", k.no["B"])
	k.give(t, "A", "", "ds_s", "B")
	k.bind(t, "ds_c", "cB", "cA", k.no["cB"])
	k.give(t, "cB2", "A", "ds_c", "cB2")
}

// [REQ-2046] [REQ-2059]
func TestMvTwoObjectsThatRecordsJoinAreOneWithItsKeysValuesAndLinksAndTheAbsorbedOnesAreClosedWithEvents(t *testing.T) {
	k := mvNew(t, mvTwo())
	mvWant(t, "open before", k.open(t), "A B R cA cB cB2")
	mvWant(t, "links before", k.links(t), "B>R cA>A cB2>B cB>B")
	w := mvTwo()
	w.note = "2"
	k.run(t, w, func(int64) { k.merge(t) })
	mvWant(t, "open", k.open(t), "A R cA cB2")
	mvWant(t, "links", k.links(t), "A>R cA>A cB2>A")
	mvWant(t, "lines", k.lines(t), "A(-) A(-) R(-) cA(A) cB(B) cB2(A) cB2(B)")
	mvWant(t, "events", strings.Join(k.events(t), "; "), "merge B>A record 3; merge cB>cA parent_merge 1")
	mvWant(t, "the values of the survivor", k.attrs(t, "A"), "A A tb")
}

// [REQ-2046]
func TestMvTheCopyOfTheKeysOfAChildThatTheRunDidNotReadStandsUnderTheParentItWentTo(t *testing.T) {
	k := mvNew(t, mvTwo())
	mvWant(t, "parents before", k.parents(t), "cA:A cB:B cB2:B")
	w := mvTwo()
	w.note = "2"
	// cB2 is not changed: the run does not receive it as changed
	texts := w.texts()
	texts["ds_c"] = strings.Replace(texts["ds_c"], "cB2,Zorvane,sn2,1,2", "cB2,Zorvane,sn2,1,1", 1)
	k.runTexts(t, texts, func(int64) {
		k.bind(t, "ds_s", "B", "A", k.no["B"])
		k.give(t, "A", "", "ds_s", "B")
		k.bind(t, "ds_c", "cB", "cA", k.no["cB"])
	})
	mvWant(t, "parents", k.parents(t), "cA:A cB:A cB2:A")
}

// [REQ-2046] [REQ-2061]
func TestMvAnObjectThatIsSplitOffComesBackWithItsKeysAndTheOneThatStaysLosesTheValuesItGave(t *testing.T) {
	k := mvNew(t, mvTwo())
	w := mvTwo()
	w.note = "2"
	k.run(t, w, func(int64) { k.merge(t) })
	w.note = "3"
	k.run(t, w, func(int64) {
		k.bind(t, "ds_s", "B", "B", 0)
		k.give(t, "B", "", "ds_s", "B")
		k.give(t, "cB2", "B", "ds_c", "cB2")
	})
	mvWant(t, "open", k.open(t), "A B R cA cB2")
	mvWant(t, "links", k.links(t), "B>R cA>A cB2>B")
	mvWant(t, "the values of the one that stays", k.attrs(t, "A"), "A A")
	mvWant(t, "the values of the one split off", k.attrs(t, "B"), "B B tb")
	events := strings.Join(k.events(t), "; ")
	if !strings.Contains(events, "split B>A record 2") {
		t.Errorf("the events: %s", events)
	}
}

// [REQ-2061]
func TestMvAnObjectThatIsNotRetiredAndLosesAllItsLinesByASplitKeepsItsNameOnly(t *testing.T) {
	k := mvNew(t, mvTwo())
	w := mvTwo()
	w.note = "2"
	k.run(t, w, func(int64) { k.merge(t) })
	// the own record of A is not in the source any more: it is closed by the third run that does not see it, and B is split off then, so that nothing gives A anything
	w.note = "3"
	w.servers, w.cpus = []string{"B,sn2,tb,R"}, []string{"cB2,sn2,1"}
	k.run(t, w, func(int64) { k.bind(t, "ds_s", "B", "A", k.no["B"]) })
	w.note = "4"
	k.run(t, w, func(int64) { k.bind(t, "ds_s", "B", "A", k.no["B"]) })
	w.note = "5"
	k.run(t, w, func(int64) {
		k.bind(t, "ds_s", "B", "B", 0)
		k.give(t, "B", "", "ds_s", "B")
	})
	mvWant(t, "open", k.open(t), "A B R cA cB2")
	// the name it had (from the record opened last, which was B's) stays, as the name and as the attribute name, and no other value
	mvWant(t, "the values", k.attrs(t, "A"), "B B")
}

// [REQ-2046]
func TestMvARecordThatMovesToAnObjectThatIsThereTakesItsValuesAndLinksAndTellsNoEvent(t *testing.T) {
	first := mvWorld{racks: []string{"R"}, servers: []string{"A,sn1,,", "A2,sn1,ta,R", "B,sn2,,"}, note: "1"}
	k := mvNew(t, first)
	mvWant(t, "open before", k.open(t), "A B R")
	mvWant(t, "links before", k.links(t), "A>R")
	second := first
	second.note = "2"
	second.servers = []string{"A,sn1,,", "A2,sn2,ta,R", "B,sn2,,"}
	k.run(t, second, func(int64) { k.bind(t, "ds_s", "A2", "B", 0) })
	mvWant(t, "open", k.open(t), "A B R")
	mvWant(t, "links", k.links(t), "B>R")
	mvWant(t, "events", strings.Join(k.events(t), "; "), "")
	mvWant(t, "the values of the one it left", k.attrs(t, "A"), "A A")
	mvWant(t, "the values of the one it went to", k.attrs(t, "B"), "A2 A2 ta")
}

// [REQ-2045] [REQ-2046]
func TestMvAMergeADecisionOfSameAsksForSaysSo(t *testing.T) {
	k := mvNew(t, mvTwo())
	w := mvTwo()
	w.note = "2"
	k.run(t, w, func(no int64) {
		k.merge(t)
		sig := func(name string) string {
			var sum []byte
			if err := k.s.e.admin.QueryRowContext(k.s.e.ctx, k.q(`SELECT sig_hash FROM {k}.object_key WHERE obj_no = $1`), k.no[name]).Scan(&sum); err != nil {
				t.Fatal(err)
			}
			return hex.EncodeToString(sum)
		}
		k.s.e.exec(t, `UPDATE sync_run SET counts = jsonb_set(counts, '{identify,exceptions}', $2::jsonb) WHERE run_no = $1`, no,
			fmt.Sprintf(`[{"type":%d,"a":"%s","b":"%s","same":true}]`, idnServerTypeNo(t), sig("B"), sig("A")))
	})
	if events := strings.Join(k.events(t), "; "); !strings.HasPrefix(events, "merge B>A decision 3") {
		t.Errorf("the events: %s", events)
	}
}

// [REQ-2046]
func TestMvAClosedIdThatComesBackWithNoKeyOfTheOtherIsToldToHaveComeBack(t *testing.T) {
	k := mvNew(t, mvTwo())
	w := mvTwo()
	w.note = "2"
	k.run(t, w, func(int64) { k.merge(t) })
	// the record of B is B again, with no line of A and nothing that says a merge had brought it to A
	k.exec(t, `UPDATE {k}.record_key SET before_no = NULL`)
	w.note = "3"
	k.run(t, w, func(int64) {
		k.bind(t, "ds_s", "B", "B", 0)
		// no line of A goes to B with it
		k.exec(t, `DELETE FROM {k}.calc_newkey`)
	})
	if events := strings.Join(k.events(t), "; "); !strings.Contains(events, "revive B>B  0") {
		t.Errorf("the events: %s", events)
	}
}
