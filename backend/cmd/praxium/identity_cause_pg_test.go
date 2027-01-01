package main

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// Why an identity event was made and which keys the absorbed object had, as the API gives them (ADR-0266 decision 10). The data is made up.

// idwHistory are the events of the KG main the filter keeps, as the API answers them, the newest first.
func (w *idwWorld) idwHistory(filter string) []map[string]any {
	w.t.Helper()
	a := w.s.splCall(w.t, http.MethodGet, "/v1/kgs/main/identity-events?limit=100"+filter, "", "")
	list, ok := irwAt(a.doc, "data").([]any)
	if a.status != http.StatusOK || !ok {
		w.t.Fatalf("the identity events %q: %d %s", filter, a.status, a.text)
	}
	out := make([]map[string]any, 0, len(list))
	for _, x := range list {
		m, _ := x.(map[string]any)
		out = append(out, m)
	}
	return out
}

// idwGrown waits until the history of main has n events and the server has no work left: the revert of an event is computed after its write has answered.
func (w *idwWorld) idwGrown(n int) {
	w.t.Helper()
	deadline := time.After(*idwWait)
	for len(w.idwHistory("")) < n || w.busy() {
		select {
		case <-deadline:
			w.t.Fatalf("the history does not come to %d events: %v", n, w.idwHistory(""))
		default:
		}
		w.wait()
	}
}

// idwTold are the events as "kind cause", in order of the words.
func idwTold(events []map[string]any) string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, fmt.Sprintf("%v %v", e["kind"], e["cause"]))
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

// idwNewest holds the events made since there were before of them, and gives them.
func (w *idwWorld) idwNewest(what string, before int, want string) []map[string]any {
	w.t.Helper()
	events := w.idwHistory("")
	made := events[:len(events)-before]
	if got := idwTold(made); got != want {
		w.t.Errorf("%s: the events are %q, wanted %q", what, got, want)
	}
	return made
}

// idwAbsorbed are the absorbed keys of the merge of an object of the type, as "scheme=value".
func idwAbsorbed(events []map[string]any, typeName string) []string {
	var out []string
	for _, e := range events {
		if e["kind"] != "merge" || e["object_type"] != typeName {
			continue
		}
		keys, _ := e["absorbed_keys"].([]any)
		for _, k := range keys {
			out = append(out, fmt.Sprintf("%v=%v", irwAt(k, "scheme"), irwAt(k, "value")))
		}
	}
	sort.Strings(out)
	return out
}

func idwKeyText(k string) string {
	scheme, value := idwStrong(idmKey{k[:1], idwValue(k)})
	return scheme + "=" + value
}

// Merges and splits say why they were made, merges say which keys the absorbed object had, the history is read by the cause, and the revert of a merge keeps those
// keys in the row. The audit record has the decisions of people.
//
// [REQ-2070] [REQ-2071] [REQ-2072]
func TestIdentityAnEventSaysItsCauseAndTheKeysOfTheAbsorbedObject(t *testing.T) {
	w := idwPair(t)
	w.cpu("c/1", "S1", "0")
	w.cpu("c/2", "U1", "0")
	s, u := w.nat("S1"), w.nat("U1")

	w.decide("same", s, u)
	w.settle("decided to be one")
	made := w.idwNewest("a decision of same", 0, "merge decision, merge parent_merge")
	// the object that stays is the one the row names
	if got := idwAbsorbed(made, "PhysicalServer"); len(got) != 1 || got[0] != idwKeyText("U1") && got[0] != idwKeyText("S1") {
		t.Errorf("the keys of the absorbed server: %q", got)
	}
	total := len(w.idwHistory(""))
	w.withdraw(s, u)
	w.settle("the decision taken back")
	w.idwNewest("the decision is taken back", total, "split decision, split parent_merge")

	// a record that gives the keys of both
	total = len(w.idwHistory(""))
	w.server("b/1", "S1 U1")
	made = w.idwNewest("a record joins the two", total, "merge parent_merge, merge record")
	// a merge of children is not reverted by itself (the merge of their parents is), and says so
	for _, e := range made {
		if e["revertible"] != (e["cause"] != "parent_merge") {
			t.Errorf("the merge of the cause %v is revertible=%v", e["cause"], e["revertible"])
		}
	}
	absorbed := idwAbsorbed(made, "PhysicalServer")
	if len(absorbed) != 1 || absorbed[0] != idwKeyText("U1") && absorbed[0] != idwKeyText("S1") {
		t.Errorf("the keys of the absorbed server: %q", absorbed)
	}
	total = len(w.idwHistory(""))
	w.server("b/1", "U1")
	w.idwNewest("the record gives one key again", total, "split parent_merge, split record")

	// a decision of different takes a merge of records back, with the keys the merge kept
	w.server("b/1", "S1 U1")
	// a record of the absorbed side alone, so that a side is left for it when the merge is reverted
	w.server("b/2", "U1")
	merges := w.idwHistory("&filter[cause][equals]=record")
	if got := idwTold(merges); got != "merge record, merge record, split record" {
		t.Errorf("the events of the cause record: %q", idwTold(merges))
	}
	i := slices.IndexFunc(merges, func(e map[string]any) bool { return e["kind"] == "merge" && e["revertible"] == true })
	if i < 0 {
		t.Fatalf("no merge of records to revert: %v", merges)
	}
	kept := idwAbsorbed(merges[i:i+1], "PhysicalServer")
	total = len(w.idwHistory(""))
	reverted := w.idwSend(http.MethodPost, fmt.Sprintf("/v1/kgs/main/identity-events/%v:revert", merges[i]["event_id"]), "", `{"reason":"two chassis after all"}`)
	idwTaken(t, reverted)
	w.idwGrown(total + 2)
	row := w.idwSend(http.MethodGet, idwItem+"/PhysicalServer", "", "")
	retired := fmt.Sprint(irwAt(merges[i], "retired", "object_id"))
	var inRow []string
	rows, _ := irwAt(row.doc, "data", "document", "rows").([]any)
	for _, r := range rows {
		keys, _ := irwAt(r, "keys").([]any)
		for _, k := range keys {
			if irwAt(k, "object") == retired {
				inRow = append(inRow, fmt.Sprintf("%v=%v", irwAt(k, "scheme"), irwAt(k, "value")))
			}
		}
	}
	if len(kept) == 0 || !slices.Equal(inRow, kept) {
		t.Errorf("the row of the revert keeps %q of the absorbed object, the merge kept %q: %s", inRow, kept, row.text)
	}
	w.idwNewest("the merge of records is reverted", total, "split decision, split parent_merge")
	audited := func(line string) bool {
		return strings.Contains(line, "duplicate_decision_proposed") && strings.Contains(line, `"identity_event"`) && !strings.Contains(line, "two chassis")
	}
	if !slices.ContainsFunc(strings.Split(w.s.errs(), "\n"), audited) {
		t.Errorf("no audit line of the revert: %s", w.s.errs())
	}

	// the decision is taken out again: the records join the two once more, because the decision changed
	total = len(w.idwHistory(""))
	idwTaken(t, w.write("PhysicalServer", nil))
	w.idwGrown(total + 2)
	w.idwNewest("the decision of the revert is taken out", total, "merge decision, merge parent_merge")

	// several causes are asked with in, and a cause nothing has gives nothing
	all := w.idwHistory("")
	two := w.idwHistory("&filter[cause][in]=decision,parent_merge")
	want := slices.DeleteFunc(slices.Clone(all), func(e map[string]any) bool { return e["cause"] != "decision" && e["cause"] != "parent_merge" })
	if len(want) == 0 || idwTold(two) != idwTold(want) {
		t.Errorf("the events of two causes: %q, wanted %q", idwTold(two), idwTold(want))
	}
	if got := w.idwHistory("&filter[cause][equals]=upgrade"); len(got) != 0 {
		t.Errorf("events of the cause upgrade: %v", got)
	}

	// an event an earlier build stored has neither
	var no int64
	if err := w.s.db.QueryRow(`SELECT kg_no FROM kg_catalog WHERE name = 'main'`).Scan(&no); err != nil {
		t.Fatal(err)
	}
	events := pgschema.Qualified(pgschema.SchemaName(no), pgschema.TableIdentityEvent)
	if _, err := w.s.db.Exec(`UPDATE ` + events + ` SET cause = '', absorbed_keys = NULL`); err != nil {
		t.Fatal(err)
	}
	for _, e := range w.idwHistory("") {
		_, cause := e["cause"]
		_, keys := e["absorbed_keys"]
		if cause || keys {
			t.Errorf("an event with nothing stored: %v", e)
		}
	}
}

// A decision about two processors of one server is the cause of their merge and of their split, as it is for the servers.
//
// [REQ-2070]
func TestIdentityTheCauseOfADecisionAboutChildrenIsTheDecision(t *testing.T) {
	w := idwPair(t)
	w.cpu("c/1", "S1", "0")
	w.cpu("c/3", "S1", "1")
	a, b := w.cpuNat("S1#0"), w.cpuNat("S1#1")
	d := w.children.decisionOf(a, b, "same", a)
	w.ruleIn("Cpu", w.children, d)
	w.settle("two processors decided to be one")
	w.idwNewest("a decision of same about two processors", 0, "merge decision")
	total := len(w.idwHistory(""))
	idwTaken(t, w.write("Cpu", nil))
	w.children.dec = nil
	w.computeModel()
	w.settle("the processors apart again")
	w.idwNewest("the decision is taken back", total, "split decision")
}

// The cause is what changed, not which run computed it: a run of a source that computes a decision taken back before the turn of the decisions does says the
// decision for the splits.
//
// [REQ-2070]
func TestIdentityARunOfASourceThatComputesAChangedDecisionSaysTheDecision(t *testing.T) {
	w := idwPair(t)
	w.cpu("c/1", "S1", "0")
	w.cpu("c/2", "U1", "0")
	w.decide("same", w.nat("S1"), w.nat("U1"))
	w.settle("decided to be one")
	// no run of the decisions can be made until the test lets it, so that the run of the source is the first to compute the change
	for _, stmt := range []string{
		`CREATE FUNCTION idw_no_turn() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF (SELECT source_id FROM source_state WHERE src_no = NEW.src_no) = '` +
			ingest.DecisionSourceID + `' THEN RAISE EXCEPTION 'held by the test'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER idw_no_turn BEFORE INSERT ON ` + pgschema.TableSyncRun + ` FOR EACH ROW EXECUTE FUNCTION idw_no_turn()`,
	} {
		if _, err := w.s.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	total := len(w.idwHistory(""))
	idwTaken(t, w.write("PhysicalServer", nil))
	if got := len(w.idwHistory("")); got != total {
		t.Fatalf("something computed the change before the run of the source: %d events, %d before", got, total)
	}
	w.run("src_a")
	w.idwNewest("the run of a source computes the decision taken back", total, "split decision, split parent_merge")
}
