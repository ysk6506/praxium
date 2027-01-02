package main

import (
	"flag"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The comparison test of ADR-0265. A KG that was kept up to date through a random order of runs, merge decisions, split decisions and upgrades must hold, after every step, what a
// KG built from nothing from the records the sources give now holds under the same decisions. CI runs one short order, seed 9, whose 8 steps have a merge, a split, a record that
// goes away, a key that changes and a decision of different; to run more:
//
//	go test ./internal/... ./cmd/praxium -run TestCvg -args -cvg.seed=1 -cvg.seeds=20 -cvg.steps=12
var (
	cvgSeeds = flag.Int("cvg.seeds", 1, "how many random orders the comparison test runs")
	cvgFirst = flag.Int("cvg.seed", 9, "the seed of the first order")
	cvgSteps = flag.Int("cvg.steps", 8, "how many steps each order has")
)

type cvgCase struct {
	s    *splServer
	rd   *cvgReader
	rng  *kernel.SeededRng
	data cvgData
	// splits are the splits applied so far, kgs the KGs the oracle made
	splits, kgs int
	// absorbed are the records each absorbed object had when it was merged, for the upgrade step
	absorbed map[string][]string
	// reads counts the reads of the main KG; opened is when each server record was last read new or changed
	reads   int
	opened  map[string]cvgOpened
	history []string
	// refused is the dump of the KG before a merge it refused; the order ends there
	refused []string
	// before is the dump of the main KG after the step before
	before []string
}

func (c *cvgCase) pick(n int) int { return int(c.rng.Uint64() % uint64(n)) }

func (c *cvgCase) one(of ...string) string { return of[c.pick(len(of))] }

func (c *cvgCase) note(format string, args ...any) {
	c.history = append(c.history, fmt.Sprintf(format, args...))
}

// runSource changes what a source says (or nothing) and reads it into the KG.
func (c *cvgCase) runSource(t *testing.T, source string) {
	t.Helper()
	switch source {
	case "src_a":
		c.changeA()
	case "src_b":
		c.changeB()
	default:
		c.changeC()
	}
	c.s.cvgPublish(c.data)
	c.read(t, source)
}

func (c *cvgCase) changeA() {
	r := &c.data.a[0]
	switch c.pick(3) {
	case 0:
		r.ip = c.one("192.0.2.10", "192.0.2.11")
	case 1:
		r.rf = c.one("rf-a1", "rf-a1x")
	}
	c.note("src_a says %+v", *r)
}

func (c *cvgCase) changeB() {
	r := &c.data.b[[]int{0, 2}[c.pick(2)]]
	switch c.pick(4) {
	case 0:
		r.host = c.one("h1.example.test", "h1x.example.test", "h1y.example.test")
	case 1:
		r.rack = c.one("T1", "T2")
	case 2:
		r.rf = c.one("rf-"+r.asset, "rf-"+r.asset+"x")
	}
	c.note("src_b says %+v", *r)
}

func (c *cvgCase) changeC() {
	switch c.pick(4) {
	case 3:
		c.data.socket = c.one("0", "2")
	case 0:
		id := c.one("c-1", "c-2")
		c.data.vendor[id] = c.one("Acme", "Initech")
	case 1:
		c.data.second = c.one("SN-1", "SN-2")
	}
	c.note("src_c says vendors %v, c-2 on %s, c-1 in socket %s", c.data.vendor, c.data.second, c.data.socket)
}

// remove takes a server record out of its source, or puts one back, and reads the source.
func (c *cvgCase) remove(t *testing.T) {
	t.Helper()
	c.takeOrPut(t, "src_b", c.one("b-2", "b-3"))
}

// takeOrPut takes a server record out of its source, or puts it back, and reads the source.
func (c *cvgCase) takeOrPut(t *testing.T, source, asset string) {
	t.Helper()
	c.data.gone[asset] = !c.data.gone[asset]
	c.note("%s: %s is gone=%v", source, asset, c.data.gone[asset])
	c.s.cvgPublish(c.data)
	// a record is closed once whole reads in a row did not give it, over a day
	c.read(t, source)
	if _, err := c.s.clock.Advance(ingest.UnseenSpan); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < ingest.UnseenRuns; i++ {
		c.read(t, source)
	}
}

// rekey changes the key that identifies a server record, or changes it back, and reads the source.
func (c *cvgCase) rekey(t *testing.T) {
	t.Helper()
	source, i := "src_b", 1+c.pick(2)
	rec := &c.data.b[i]
	if c.pick(3) == 0 {
		source, rec = "src_a", &c.data.a[1]
	}
	rec.key = cvgToggle(rec.key, "x", "")
	c.note("%s: %s has the key %s", source, rec.asset, rec.key)
	c.s.cvgPublish(c.data)
	c.read(t, source)
}

// apart decides that two servers are two things.
func (c *cvgCase) apart(t *testing.T) bool {
	t.Helper()
	ids, objects := c.candidates(t)
	if len(ids) == 0 {
		return false
	}
	id := ids[c.pick(len(ids))]
	records, _ := c.s.cvgRecords(t, "main")
	a := c.s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-candidates/"+id+":propose", splKeyOf("decide"), `{"verdict":"different","reason":"two chassis"}`)
	if a.status != http.StatusCreated {
		return false
	}
	c.note("{%s} and {%s} are decided to be two", strings.Join(records[objects[id][0]], " "), strings.Join(records[objects[id][1]], " "))
	return true
}

// servers are the ids of the live servers of the main KG.
func (c *cvgCase) servers(t *testing.T) map[string]bool {
	t.Helper()
	a := c.s.splCall(t, http.MethodPost, "/v1/kgs/main/objects:search", "", `{"object_type":"PhysicalServer","shape":"items","limit":100}`)
	out := map[string]bool{}
	list, _ := irwAt(a.doc, "data").([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		out[fmt.Sprint(m["object_id"])] = true
	}
	return out
}

// candidates are the candidates whose two objects are live servers, in an order that does not depend on the time.
func (c *cvgCase) candidates(t *testing.T) (ids []string, objects map[string][2]string) {
	t.Helper()
	live := c.servers(t)
	a := c.s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates?limit=50", "", "")
	list, _ := irwAt(a.doc, "data").([]any)
	objects = map[string][2]string{}
	for _, x := range list {
		m, _ := x.(map[string]any)
		objs, _ := m["objects"].([]any)
		if len(objs) != 2 {
			continue
		}
		var pair [2]string
		for i, o := range objs {
			pair[i] = fmt.Sprint(o.(map[string]any)["object_id"])
		}
		if live[pair[0]] && live[pair[1]] {
			id, _ := m["candidate_id"].(string)
			ids, objects[id] = append(ids, id), pair
		}
	}
	sort.Strings(ids)
	return ids, objects
}

// merge decides that two servers are one thing, with a survivor picked at random.
func (c *cvgCase) merge(t *testing.T) bool {
	t.Helper()
	ids, objects := c.candidates(t)
	if len(ids) == 0 {
		return false
	}
	id := ids[c.pick(len(ids))]
	pair := objects[id]
	keep := c.pick(2)
	survivor, absorbed := pair[keep], pair[1-keep]
	records, _ := c.s.cvgRecords(t, "main")
	before := c.s.cvgDump(t, c.rd, "main")
	body := `{"verdict":"same","reason":"the same chassis, read twice","survivor":"` + survivor + `"}`
	a := c.s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-candidates/"+id+":propose", splKeyOf("decide"), body)
	if a.status != http.StatusCreated || irwAt(a.doc, "data", "state") != "merged" {
		c.note("merge of %v refused: %d", records[absorbed], a.status)
		return false
	}
	what := fmt.Sprintf("merge {%s} into {%s}", strings.Join(records[absorbed], " "), strings.Join(records[survivor], " "))
	if c.settled(t, id) == "blocked" {
		// the KG cannot hold the two as one now (e.g. the merged server would stand in two racks): the decision stays and nothing is merged
		c.note("%s, which the KG refuses", what)
		c.refused = before
		return true
	}
	c.note("%s", what)
	c.absorbed[absorbed] = records[absorbed]
	return true
}

// settled waits until the server has applied the decision about the candidate, the computing of the range included, or has refused it, and says which.
func (c *cvgCase) settled(t *testing.T, id string) (state string) {
	t.Helper()
	ask := func() {
		c.s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-scans:rescan", splKeyOf("rescan"), `{"object_type":"PhysicalServer"}`)
	}
	splWait(t, "the decision is applied or refused", ask, func() bool {
		a := c.s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+id, "", "")
		state, _ = irwAt(a.doc, "data", "apply_state").(string)
		return state == "applied" || state == "blocked"
	})
	return state
}

// mergedRows are the merges that stand, as survivor and absorbed, in an order that does not depend on the time.
func (c *cvgCase) mergedRows(t *testing.T) [][2]string {
	t.Helper()
	var out [][2]string
	for _, m := range c.s.standingMerges(t, "main") {
		out = append(out, [2]string{m.survivor, m.absorbed})
	}
	return out
}

// split reverts one of the merges that stand.
func (c *cvgCase) split(t *testing.T) bool {
	t.Helper()
	rows := c.mergedRows(t)
	if len(rows) == 0 {
		return false
	}
	r := rows[c.pick(len(rows))]
	if a := c.s.splRevertWith(t, r[1], ""); a.status != http.StatusCreated {
		c.note("split of %v refused: %d", c.absorbed[r[1]], a.status)
		return false
	}
	c.note("split {%s} off", strings.Join(c.absorbed[r[1]], " "))
	// a record that is gone from its source opens no object again: when every record the merge took over is gone, there is nothing to split off and no event of a split
	if !slices.ContainsFunc(c.absorbed[r[1]], func(rec string) bool { return !c.data.gone[rec[strings.LastIndex(rec, "/")+1:]] }) {
		c.reverted(t)
		return true
	}
	c.splits++
	c.s.splApplied(t, "split", c.splits)
	return true
}

// reverted waits until the server has computed a revert that splits nothing off, and holds that no event of a split was added.
func (c *cvgCase) reverted(t *testing.T) {
	t.Helper()
	ask := func() {
		c.s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-scans:rescan", splKeyOf("rescan"), `{"object_type":"PhysicalServer"}`)
	}
	ask()
	splWait(t, "the revert is computed", ask, func() bool { return c.s.splComputed(t) })
	n := 0
	for _, e := range c.s.splEvents(t) {
		if e.kind == "split" {
			n++
		}
	}
	if n != c.splits {
		t.Errorf("the history has %d events of split after a revert of a merge of records that are gone, want %d", n, c.splits)
	}
}

// upgrade makes a merge look as an earlier release left it (its records still under the absorbed object, and no mark that the work was done), lets a source be read, which is what
// loses values, and waits for the server to mend it.
func (c *cvgCase) upgrade(t *testing.T) bool {
	t.Helper()
	rows := c.mergedRows(t)
	if len(rows) == 0 {
		return false
	}
	r := rows[c.pick(len(rows))]
	records := c.absorbed[r[1]]
	// the source read next is one that gave the absorbed object nothing, so that only records of the survivor are read again
	source := "src_b"
	if strings.Contains(strings.Join(records, " "), "src_b/") {
		source = "src_a"
	}
	c.note("upgrade of the merge of {%s}, then a changed %s is read", strings.Join(records, " "), source)
	c.s.cvgAge(t, r[0], r[1], records)
	c.touch(source)
	c.s.cvgPublish(c.data)
	c.read(t, source)
	return true
}

// touch changes a value that is no key in every server record of a source.
func (c *cvgCase) touch(source string) {
	for i := range c.data.a {
		if source == "src_a" {
			c.data.a[i].ip = cvgToggle(c.data.a[i].ip, "0", "1")
		}
	}
	for i := range c.data.b {
		if source == "src_b" {
			c.data.b[i].host = cvgToggle(c.data.b[i].host, ".test", ".invalid")
		}
	}
}

// cvgToggle swaps one of the two endings of a value for the other.
func cvgToggle(v, one, other string) string {
	if head, ok := strings.CutSuffix(v, one); ok {
		return head + other
	}
	head, _ := strings.CutSuffix(v, other)
	return head + one
}

// cvgAge puts the merge of the two objects into the state an earlier release left.
func (s *splServer) cvgAge(t *testing.T, survivor, absorbed string, records []string) {
	t.Helper()
	schema := s.mprSchema(t)
	rref, obj := pgschema.Qualified(schema, pgschema.TableRecordRef), pgschema.Qualified(schema, pgschema.TableObject)
	for _, rec := range records {
		source, key, _ := strings.Cut(rec, "/")
		if _, err := s.db.Exec(`UPDATE `+rref+` r SET target_no = (SELECT obj_no FROM `+obj+` WHERE ref = $1)
			WHERE r.role IN (1, 4) AND r.target_no = (SELECT obj_no FROM `+obj+` WHERE ref = $2) AND r.key = $3
			AND r.src_no = (SELECT ss.src_no FROM source_state ss JOIN kg_catalog k ON k.kg_id = ss.kg_id WHERE k.name = 'main' AND ss.source_id = $4)`, absorbed, survivor, key, source); err != nil {
			t.Fatal(err)
		}
	}
	// an earlier release marked no record to be read again for a merge
	if _, err := s.db.Exec(`UPDATE `+rref+` SET state = $1 WHERE state = $2 AND target_no IN (SELECT obj_no FROM `+obj+` WHERE ref IN ($3, $4))`, pgschema.RefResolved, pgschema.RefUnresolved, survivor, absorbed); err != nil {
		t.Fatal(err)
	}
	s.decisionsAgain(t, "main", absorbed)
}

// quiet waits until the server has no work left about the decisions.
func (c *cvgCase) quiet(t *testing.T) {
	t.Helper()
	ask := func() {
		c.s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-scans:rescan", splKeyOf("rescan"), `{"object_type":"PhysicalServer"}`)
	}
	splWait(t, "no work is left about the decisions", ask, func() bool {
		return c.s.decisionsDue(t, "main") == 0
	})
}

// step does one step picked at random and says what it was.
func (c *cvgCase) step(t *testing.T) string {
	t.Helper()
	for {
		switch c.pick(16) {
		case 0, 1:
			c.runSource(t, "src_a")
			return "run src_a"
		case 2, 3:
			c.runSource(t, "src_b")
			return "run src_b"
		case 4:
			c.runSource(t, "src_c")
			return "run src_c"
		case 5, 6, 7:
			if c.merge(t) {
				return "merge"
			}
		case 8, 9:
			if c.split(t) {
				return "split"
			}
		case 12:
			c.remove(t)
			return "remove or restore a record"
		case 13:
			c.rekey(t)
			return "change a key"
		case 14:
			if c.apart(t) {
				return "different"
			}
		case 15:
			c.runSource(t, "src_c")
			return "run src_c"
		default:
			if c.upgrade(t) {
				return "upgrade"
			}
		}
	}
}

// cvgSettles is how many times the two KGs are compared before they are said to differ.
const cvgSettles = 60

// same holds that the kept KG is the one built from nothing, and says where the order of steps got if it is not.
func (c *cvgCase) same(t *testing.T, seed, step int, what string) bool {
	t.Helper()
	c.quiet(t)
	ref := ""
	if c.refused == nil {
		ref = c.build(t)
	}
	// the decisions are applied to each KG in the server's own time: the two are compared until they agree, or for long enough
	var diff []string
	for i := 0; i < cvgSettles; i++ {
		// a merge the KG refused is no part of what a build from nothing gives (ADR-0265): all it is held to is that it changed nothing
		want := c.refused
		if want == nil {
			want = c.s.cvgDump(t, c.rd, ref)
		}
		kept := c.s.cvgDump(t, c.rd, "main")
		diff = cvgKeptEnds(cvgDiff(kept, want), c.before)
		if len(diff) == 0 {
			c.before = kept
			return true
		}
		time.Sleep(200 * time.Millisecond)
		c.quiet(t)
	}
	if len(diff) > 60 {
		diff = append(diff[:60], fmt.Sprintf("... and %d more", len(diff)-60))
	}
	t.Errorf("seed %d, step %d (%s): the KG is not the one built from nothing\nthe steps:\n  %s\nthe differences:\n  %s", seed, step, what, strings.Join(c.history, "\n  "), strings.Join(diff, "\n  "))
	return false
}

// [REQ-2010]
func TestCvgTheKGIsWhatItWouldBeIfBuiltFromNothingAfterEveryStep(t *testing.T) {
	for seed := *cvgFirst; seed < *cvgFirst+*cvgSeeds; seed++ {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) { cvgOrder(t, seed, *cvgSteps) })
	}
}

// [REQ-2046]
// An order that found an object left with no record: two servers are merged, and the KG is then as an earlier release left it, so that the records of the absorbed one
// move to the survivor again without a line of the index going along. The object they leave is closed.
func TestCvgAnObjectItsRecordsLeaveAtAnUpgradeIsClosed(t *testing.T) { cvgOrder(t, 7, 2) }

// [REQ-2046]
// An order that reverts a merge after the record it took over has gone from its source: no object is opened again, so the history gets no event of a split.
func TestCvgARevertOfAMergeOfARecordThatIsGoneSplitsNothing(t *testing.T) { cvgOrder(t, 10, 6) }

// cvgOrder holds the comparison after each of the steps of the order the seed gives.
func cvgOrder(t *testing.T, seed, steps int) {
	t.Helper()
	s := cvgUp(t)
	c := &cvgCase{s: s, rd: cvgOpen(t, s.dsn), rng: kernel.NewSeededRng(uint64(seed)), data: cvgStart(), absorbed: map[string][]string{}, opened: map[string]cvgOpened{}}
	s.cvgPublish(c.data)
	for _, source := range []string{"src_a", "src_b", "src_c"} {
		c.read(t, source)
	}
	defer func() { t.Logf("the steps: %s", strings.Join(c.history, "; ")) }()
	if !c.same(t, seed, 0, "the first reads") {
		return
	}
	for step := 1; step <= steps; step++ {
		if what := c.step(t); !c.same(t, seed, step, what) || c.refused != nil {
			return
		}
	}
}
