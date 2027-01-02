package main

import (
	"flag"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The properties of ADR-0266 over random orders on PostgreSQL: after every step (a source read, a record that goes or comes back, a decision added, refused or withdrawn) the
// KG is the one the reference model says, ids included; reading everything again changes nothing; and a KG built from nothing, in the order the records were last opened and
// with the sources in another order, holds the same groups, values, identifiers and links. CI runs four fixed orders (ADR-0266); to run more:
//
//	go test ./cmd/praxium -run TestIdentityRandom -args -idw.seed=100 -idw.seeds=10 -idw.steps=12 -idw.wait=25s
var (
	idwSeeds = flag.Int("idw.seeds", 4, "how many random orders the identity property test runs")
	idwFirst = flag.Int("idw.seed", 3, "the seed of the first order")
	idwSteps = flag.Int("idw.steps", 9, "how many steps each order has")
)

type idwRandom struct {
	*idwWorld
	rng *kernel.SeededRng
}

func (r *idwRandom) pick(n int) int { return int(r.rng.Uint64() % uint64(n)) }

func (r *idwRandom) one(of ...string) string { return of[r.pick(len(of))] }

var idwRandomServers = []string{"a/1", "a/2", "b/1", "b/2", "b/3"}

// keys are keys picked at random, at least one, with two values of each kind.
func (r *idwRandom) keys() string {
	for {
		var out []string
		for _, s := range []string{"S", "U", "M"} {
			if r.pick(100) < 45 {
				out = append(out, s+r.one("1", "2"))
			}
		}
		if len(out) > 0 {
			return strings.Join(out, " ")
		}
	}
}

// objects are the server objects a decision may be about: those with a record that is not the one that always stays.
func (r *idwRandom) objects() []string {
	var out []string
	for _, b := range r.model.out {
		if slices.ContainsFunc(b.recs, func(n string) bool { return !strings.HasSuffix(n, "/0") }) {
			out = append(out, b.id)
		}
	}
	sort.Strings(out)
	return out
}

func (r *idwRandom) pair() (string, string, bool) {
	ids := r.objects()
	if len(ids) < 2 {
		return "", "", false
	}
	i := r.pick(len(ids))
	return ids[i], ids[(i+1+r.pick(len(ids)-1))%len(ids)], true
}

// refused finds a row that contradicts the rows there are.
func (r *idwRandom) refused() (verdict, a, b string, ok bool) {
	ids := r.objects()
	for _, verdict := range []string{"different", "same"} {
		for _, a := range ids {
			for _, b := range ids {
				if a == b {
					continue
				}
				d := r.decision(verdict, a, b)
				if !slices.ContainsFunc(r.model.dec, func(x idmDecision) bool { return x.pair == d.pair }) && idmRefusal(r.model.dec, d) != "" {
					return verdict, a, b, true
				}
			}
		}
	}
	return "", "", "", false
}

// step does one operation picked at random; it says what it was, "" when the one picked cannot be done now.
func (r *idwRandom) step() string {
	r.t.Helper()
	switch c := r.pick(100); {
	case c < 35:
		name := r.one(idwRandomServers...)
		r.server(name, r.keys())
		return "keys"
	case c < 43:
		name := r.one(idwRandomServers...)
		rec, ok := r.servers[name]
		if !ok {
			return ""
		}
		rec.rack, rec.host = r.one("T1", "T2", "T3"), "h-"+r.one("x", "y")+".example.test"
		if name[0] == 'b' {
			rec.mem = 64 + 64*r.pick(3)
		}
		r.set(name, rec)
		r.run(idwSourceOf(name))
		return "values"
	case c < 50:
		name := r.one(idwRandomServers...)
		if _, ok := r.servers[name]; !ok {
			return ""
		}
		r.remove(name)
		return "a record goes"
	case c < 60:
		name, parent, socket := "c/"+r.one("1", "2"), r.one("S1", "S2", "U1", "U2"), r.one("0", "1")
		// The two kinds of naming are two datasets, so to the server it is another record, and the old one stays until the reads
		// that did not give it have retired it. The model has one record, so the old one is taken out first.
		if c, ok := r.cpus[name]; ok && c.by != parent[:1] {
			r.remove(name)
		}
		r.cpu(name, parent, socket)
		return "processor"
	case c < 82:
		a, b, ok := r.pair()
		if !ok {
			return ""
		}
		verdict := r.one("same", "same", "different")
		if slices.ContainsFunc(r.model.dec, func(x idmDecision) bool { return x.pair == r.decision(verdict, a, b).pair }) {
			return ""
		}
		r.decide(verdict, a, b)
		return "decide"
	case c < 87:
		verdict, a, b, ok := r.refused()
		if !ok {
			return ""
		}
		r.decide(verdict, a, b)
		return "a row that is refused"
	default:
		if len(r.model.dec) == 0 {
			return ""
		}
		d := r.model.dec[r.pick(len(r.model.dec))]
		r.withdraw(d.pair[0], d.pair[1])
		return "withdraw"
	}
}

// events counts the identity history.
func (w *idwWorld) events() int {
	a := w.s.splCall(w.t, http.MethodGet, "/v1/kgs/main/identity-events?limit=100", "", "")
	list, ok := irwAt(a.doc, "data").([]any)
	if a.status != http.StatusOK || !ok {
		w.t.Fatalf("the identity events: %d %s", a.status, a.text)
	}
	return len(list)
}

// again reads every source once more with nothing changed, which may change nothing: not the KG and not the history of identity.
func (w *idwWorld) again() {
	w.t.Helper()
	w.settle("before reading again")
	events := w.events()
	for _, source := range []string{"src_a", "src_b", "src_c"} {
		w.run(source)
	}
	w.note("every source is read again")
	w.settle("read again")
	if got := w.events(); got != events {
		w.t.Errorf("reading again added %d events to the history of identity", got-events)
	}
}

// byRecords names every object of a state by its records instead of its id, so that two KGs can be compared.
func idwByRecords(s idwState) idwState {
	name := map[string]string{}
	for obj, f := range s {
		kind, id, _ := strings.Cut(obj, " ")
		name[id] = strings.Join(f["records"], "")
		if kind == "cpu" {
			name[id] = "cpu of " + name[id]
		}
	}
	out := idwState{}
	for obj, f := range s {
		kind, _, _ := strings.Cut(obj, " ")
		key := kind + " {" + strings.Join(f["records"], "") + "}"
		for field, v := range f {
			if field == "part_of" && len(v) == 1 {
				v = []string{name[v[0]]}
			}
			out.set(key, field, v...)
		}
	}
	return out
}

// openedBy publishes a source with only the records of it that were last opened no later than the read.
func (w *idwWorld) openedBy(source string, read int) {
	keep := *w
	keep.servers, keep.cpus = map[string]idwServer{}, map[string]idwCPU{}
	for name, r := range w.servers {
		if idwSourceOf(name) != source || w.opened[name] <= read {
			keep.servers[name] = r
		}
	}
	for name, c := range w.cpus {
		if idwSourceOf(name) != source || w.opened[name] <= read {
			keep.cpus[name] = c
		}
	}
	keep.publish()
}

// expectedAsOpenedIn is what the model says of a KG with the order in which that KG opened the records (ADR-0148, ADR-0150 decision 3). The sequence of a KG moves only
// when the KG changes, so reads of records that find no object yet open them at one place, whatever order they had in the KG main.
func (w *idwWorld) expectedAsOpenedIn(kg string) idwState {
	t := w.t
	t.Helper()
	var id string
	var no int64
	if err := w.s.db.QueryRow(`SELECT kg_id, kg_no FROM kg_catalog WHERE name = $1`, kg).Scan(&id, &no); err != nil {
		t.Fatal(err)
	}
	rows, err := w.s.db.Query(`SELECT ss.source_id, r.key, r.opened_seq FROM `+pgschema.Qualified(pgschema.SchemaName(no), pgschema.TableRawRecord)+
		` r JOIN source_state ss ON ss.kg_id = $1 AND ss.src_no = r.src_no`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	opened := map[string]int{}
	for rows.Next() {
		var source, key string
		var seq int
		if err := rows.Scan(&source, &key, &seq); err != nil {
			t.Fatal(err)
		}
		opened[strings.TrimPrefix(source, "src_")+"/"+key] = seq
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	keep := w.opened
	w.opened = opened
	defer func() { w.opened = keep }()
	return w.expected()
}

// rebuilt makes a new KG, reads the sources into it in the order given (each in the order its records were opened) and holds it to the model.
func (w *idwWorld) rebuilt(kg string, order ...string) {
	t := w.t
	t.Helper()
	if a := w.s.splCall(t, http.MethodPost, "/v1/kgs", splKeyOf("kg"), `{"name":"`+kg+`","role":"test"}`); a.status != http.StatusCreated {
		t.Fatalf("make the KG: %d %s", a.status, a.text)
	}
	for _, source := range order {
		var reads []int
		for name, read := range w.opened {
			if idwSourceOf(name) == source {
				reads = append(reads, read)
			}
		}
		slices.Sort(reads)
		for _, read := range slices.Compact(reads) {
			w.openedBy(source, read)
			w.s.cvgRun(t, kg, source)
		}
	}
	w.publish()
	want := idwByRecords(w.expectedAsOpenedIn(kg))
	w.note("the KG %s is built from nothing, the sources in the order %v", kg, order)
	deadline := 100
	for {
		diff := idwDiff(want, idwByRecords(w.observed(kg)))
		if len(diff) == 0 && !w.busy() {
			return
		}
		if deadline--; deadline < 0 {
			t.Fatalf("the KG %s built from nothing is not what the rules give\n  %s", kg, strings.Join(diff, "\n  "))
		}
		w.wait()
	}
}

// [REQ-2040] [REQ-2043] [REQ-2044] [REQ-2054]
func TestIdentityRandomOrdersGiveWhatTheReferenceModelGives(t *testing.T) {
	pgconn.TestInParallel(t)
	for seed := *idwFirst; seed < *idwFirst+*idwSeeds; seed++ {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			t.Parallel()
			r := &idwRandom{idwWorld: idwUp(t, idwOptions{}), rng: kernel.NewSeededRng(uint64(seed))}
			r.settle("the first reads")
			for step := 1; step <= *idwSteps; step++ {
				what := ""
				for what == "" {
					what = r.step()
				}
				r.settle(fmt.Sprintf("seed %d, step %d (%s)", seed, step, what))
			}
			r.again()
			r.rebuilt("fresh", "src_a", "src_b", "src_c")
			r.rebuilt("shuffled", "src_c", "src_b", "src_a")
		})
	}
}
