package main

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// What the case tests of ADR-0266 (identity_cases*_pg_test.go) say of a KG: which records each object holds, by the key its id is made from, the merge events and what an
// old id answers. Every case also holds the KG to the reference model (ids, records, values, identifiers and links).

// nat is the id made from a key of a server written as "S1".
func (w *idwWorld) nat(k string) string { return w.model.nat(idmKey{k[:1], idwValue(k)}) }

// cpuNat is the id made from the key of a processor: the id of its server, made from the key given, and the socket. "S1#0".
func (w *idwWorld) cpuNat(k string) string {
	parent, socket, _ := strings.Cut(k, "#")
	return w.children.nat(idmKey{"C", w.nat(parent) + "|" + socket})
}

// idwWanted reads "S1: a/1 b/1" lines into the records of each id.
func idwWanted(id func(string) string, lines []string) map[string]string {
	out := map[string]string{}
	for _, line := range lines {
		key, records, _ := strings.Cut(line, ": ")
		out[id(key)] = idwRecords(strings.Fields(records))
	}
	return out
}

// idwOfCase are the objects of a state that hold a record other than the ones that always stay, by their id.
func idwOfCase(s idwState, kind string) map[string]string {
	out := map[string]string{}
	for obj, f := range s {
		of, id, _ := strings.Cut(obj, " ")
		records := strings.Join(f["records"], "")
		if of == kind && slices.ContainsFunc(strings.Fields(records), func(r string) bool { return !strings.Contains(r, "/0") }) {
			out[id] = records
		}
	}
	return out
}

func (w *idwWorld) named(records map[string]string) string {
	keys := map[string]string{}
	for _, m := range []*idmModel{w.model, w.children} {
		for _, b := range m.out {
			for _, k := range b.keys {
				keys[m.nat(k)] = k.String()
			}
		}
	}
	for _, s := range []string{"S1", "S2", "S7", "S9", "U1", "U2", "M1", "M2"} {
		keys[w.nat(s)] = s
	}
	var out []string
	for id, r := range records {
		name := keys[id]
		if name == "" {
			name = id
		}
		out = append(out, name+": "+r)
	}
	sort.Strings(out)
	return "[" + strings.Join(out, "; ") + "]"
}

// objectsAre holds the objects of one kind to what the case says: the reference model first (when it says another thing the fault is in the test or in the model, not
// in the server), then the KG main, values and links included.
func (w *idwWorld) objectsAre(what, kind string, want map[string]string) {
	w.t.Helper()
	if got := idwOfCase(w.expected(), kind); !maps.Equal(got, want) {
		w.t.Fatalf("%s: the reference model gives %s, the case of the ADR says %s", what, w.named(got), w.named(want))
	}
	w.settle(what)
}

// are holds the servers to "S1: a/1 b/1" lines: an object with the id made from that key holds those records, and there is no other object.
func (w *idwWorld) are(what string, lines ...string) {
	w.t.Helper()
	w.objectsAre(what, "server", idwWanted(w.nat, lines))
}

// cpusAre is are for the processors: "S1#0: c/1 c/2".
func (w *idwWorld) cpusAre(what string, lines ...string) {
	w.t.Helper()
	w.objectsAre(what, "cpu", idwWanted(w.cpuNat, lines))
}

// newKG makes another KG of the server. The decisions of the server apply to it too (ADR-0264 decision 11).
func (w *idwWorld) newKG(kg string) {
	w.t.Helper()
	if a := w.s.splCall(w.t, http.MethodPost, "/v1/kgs", splKeyOf("kg"), `{"name":"`+kg+`","role":"test"}`); a.status != http.StatusCreated {
		w.t.Fatalf("make the KG: %d %s", a.status, a.text)
	}
}

// readInto publishes the world as it is, with other server records when some are given, and reads one source into a KG. It does not change what the model of main read.
func (w *idwWorld) readInto(kg, source string, servers map[string]idwServer) {
	w.t.Helper()
	keep := w.servers
	if servers != nil {
		w.servers = servers
	}
	w.publish()
	w.read1(kg, source)
	w.servers = keep
	w.publish()
	w.note("the KG %s reads %s", kg, source)
}

// kgAre waits until the servers of a KG are the lines given (see are) and the server is quiet.
func (w *idwWorld) kgAre(kg, what string, lines ...string) {
	w.t.Helper()
	want := idwWanted(w.nat, lines)
	deadline := time.After(*idwWait)
	for {
		got := idwOfCase(w.observed(kg), "server")
		if maps.Equal(got, want) && !w.busy() {
			return
		}
		select {
		case <-deadline:
			w.t.Fatalf("%s: the KG %s has %s, the case of the ADR says %s", what, kg, w.named(got), w.named(want))
		default:
		}
		w.wait()
	}
}

// kgEvents is the identity history of a KG, the newest first.
func (w *idwWorld) kgEvents(kg string) []splEvent {
	w.t.Helper()
	a := w.s.splCall(w.t, http.MethodGet, "/v1/kgs/"+kg+"/identity-events?limit=100", "", "")
	list, ok := irwAt(a.doc, "data").([]any)
	if a.status != http.StatusOK || !ok {
		w.t.Fatalf("the identity events: %d %s", a.status, a.text)
	}
	var out []splEvent
	for _, x := range list {
		out = append(out, splEvent{id: fmt.Sprint(irwAt(x, "event_id")), kind: fmt.Sprint(irwAt(x, "kind")),
			retired: fmt.Sprint(irwAt(x, "retired", "object_id")), into: fmt.Sprint(irwAt(x, "into", "object_id"))})
	}
	return out
}

// hasMerge holds that the history of a KG has a merge of the object of one key, and that reading its id there answers the object of the other. The history may say the
// merge went into an object that went on into that one, so the object it names is not held.
func (w *idwWorld) hasMerge(kg, what, from, into string) {
	w.t.Helper()
	events := w.kgEvents(kg)
	if !slices.ContainsFunc(events, func(e splEvent) bool { return e.kind == "merge" && e.retired == w.nat(from) }) {
		w.t.Errorf("%s: no merge event of %s in the KG %s (%d events)", what, from, kg, len(events))
	}
	a := w.s.splCall(w.t, http.MethodGet, "/v1/kgs/"+kg+"/objects/"+w.nat(from), "", "")
	if id, _ := irwAt(a.doc, "data", "object", "object_id").(string); a.status != http.StatusOK || id != w.nat(into) {
		w.t.Errorf("%s: the id of %s answers %d as %q in the KG %s, wanted the object of %s", what, from, a.status, id, kg, into)
	}
}

// eventsStay reads every source into main once more with nothing changed, which may add no event and change nothing.
func (w *idwWorld) eventsStay(what string) {
	w.t.Helper()
	w.again()
	w.note("%s: computed again", what)
}

// answers holds what an id answers in main: the object wanted, and that it says it was asked by the old id when the two differ.
func (w *idwWorld) answers(what, id, want string) {
	w.t.Helper()
	o := w.s.splGet(w.t, id)
	from := ""
	if id != want {
		from = id
	}
	if o.status != http.StatusOK || o.id != want || o.from != from {
		w.t.Errorf("%s: the id %s answered %d as %q (asked by %q), wanted %s", what, id, o.status, o.id, o.from, want)
	}
}

// runSays reads a source and holds that the report of the run names a problem code.
func (w *idwWorld) runSays(source, code string) {
	w.t.Helper()
	if done := w.run(source); !strings.Contains(done.text, `"`+code+`"`) {
		w.t.Errorf("the report of the run of %s does not say %s: %s", source, code, done.text)
	}
}

// with puts server records of one source into the world without reading, "a/1", "S1 U1".
func (w *idwWorld) with(name, keys string) { w.set(name, idwKeys(w.servers[name], keys)) }

// pair is two servers, one of each source, each its own object: a/1 keyed by S1 and b/1 by U1.
func idwPair(t *testing.T) *idwWorld {
	t.Helper()
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.server("b/1", "U1")
	w.are("two servers", "S1: a/1", "U1: b/1")
	return w
}
