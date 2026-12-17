package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// splKeyLines are the key lines the refusal of a split names in the problems of a candidate.
func (s *splServer) splKeyLines(t *testing.T, candidate string) []map[string]any {
	t.Helper()
	a := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", "")
	var out []map[string]any
	list, _ := irwAt(a.doc, "data", "problems").([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		lines, _ := m["key_lines"].([]any)
		for _, l := range lines {
			line, _ := l.(map[string]any)
			out = append(out, line)
		}
	}
	return out
}

// [REQ-1934]
// The split of a merge is refused because a key line cannot be told to be the absorbed side's (the two sides are records of one source, and the source changed the key of one while
// they were merged). The refusal lists the line by a reference, the name of its key, its two sides and its source, and no value. A person proposes the revert again and says which
// object keeps the line: a proposal that gives another line, or none of those listed, or the line to a third object, is refused with the list; the one that gives it is approved
// and merged like any revert, the job splits, and reading both sources again leaves two objects, each with its own values and nothing mixed.
func TestSplAKeyLineThatCannotBeToldIsGivenToASideByTheDecision(t *testing.T) {
	s := splUpTwoKeys(t)
	s.a.set("/servers", splServerA("a-9", "SN-9", "192.0.2.99"))
	s.b.set("/servers", splServerB2("b-1", "", "RF-1", "192.0.2.10", "h1.example.test", "SNB-1"), splServerB2("b-2", "uuid-2", "", "192.0.2.10", "h2.example.test", ""))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idR := ids["b-2"], ids["b-1"]
	candidate := s.splCandidate(t, idS, idR)
	s.splDecide(t, candidate, "same", idS)
	s.splApplied(t, "merge", 1)
	s.b.set("/servers", splServerB2("b-1", "", "RF-1b", "192.0.2.10", "h1.example.test", "SNB-1"), splServerB2("b-2", "uuid-2", "", "192.0.2.10", "h2.example.test", ""))
	s.splRunClean(t, "src_b", "source_conflict")

	// the split is refused, and the refusal says which line and how to go on
	s.splRevert(t, idR)
	var lines []map[string]any
	splWait(t, "the split is told as refused with its lines", func() {
		s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-scans:rescan", splKeyOf("rescan"), `{"object_type":"PhysicalServer"}`)
	}, func() bool { lines = s.splKeyLines(t, candidate); return len(lines) > 0 })
	if len(lines) != 1 {
		t.Fatalf("the key lines of the refusal: %v", lines)
	}
	line := fmt.Sprint(lines[0]["line"])
	if !regexp.MustCompile(`^kl-[0-9a-f]{16}$`).MatchString(line) || lines[0]["key"] != "redfish_system_id" ||
		fmt.Sprint(lines[0]["sides"]) != fmt.Sprint([]any{idR, idS}) || fmt.Sprint(lines[0]["sources"]) != "[src_b]" {
		t.Errorf("the key line: %v (the absorbed %s, the survivor %s)", lines[0], idR, idS)
	}
	problems, _ := json.Marshal(irwAt(s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", "").doc, "data", "problems"))
	for _, value := range []string{"RF-1", "RF-1b"} {
		if strings.Contains(string(problems), value) {
			t.Errorf("the problems tell the value %s: %s", value, problems)
		}
	}
	if !strings.Contains(s.splApply(t, candidate), "key_origin_unclear") {
		t.Fatalf("the split is not told as refused: %s", s.splApply(t, candidate))
	}

	// a decision that assigns what is not listed, twice, or to a third object is refused with the list, and changes nothing
	third := ids["a-9"]
	for what, body := range map[string]string{
		"a line that is not listed": fmt.Sprintf(`[{"line":"kl-0000000000000000","keeps":%q}]`, idR),
		"the line twice":            fmt.Sprintf(`[{"line":%q,"keeps":%q},{"line":%q,"keeps":%q}]`, line, idR, line, idR),
		"a third object":            fmt.Sprintf(`[{"line":%q,"keeps":%q}]`, line, third),
		"a line and one more":       fmt.Sprintf(`[{"line":%q,"keeps":%q},{"line":"kl-0000000000000000","keeps":%q}]`, line, idR, idR),
	} {
		a := s.splRevertWith(t, idR, body)
		if a.status != http.StatusUnprocessableEntity && a.status != http.StatusBadRequest || !strings.Contains(a.text, "key_assignments") || !strings.Contains(a.text, line) {
			t.Errorf("%s: %d %s", what, a.status, a.text)
		}
	}
	if got := splKinds(s.splEvents(t)); strings.Contains(got, "split") {
		t.Fatalf("a split was made by a decision that was refused: %s", got)
	}

	// the decision that gives the line to the absorbed object is approved and applied like any revert
	if a := s.splRevertWith(t, idR, fmt.Sprintf(`[{"line":%q,"keeps":%q}]`, line, idR)); a.status != http.StatusCreated {
		t.Fatalf("the revert with the key assignments: %d %s", a.status, a.text)
	}
	s.splApplied(t, "split", 1)
	if got := s.splKeyLines(t, candidate); len(got) != 0 {
		t.Errorf("the split is done and still lists key lines: %v", got)
	}

	// reading both sources again leaves two objects with the values of their own records
	s.splRunClean(t, "src_b")
	s.splRunClean(t, "src_a")
	s.splIs(t, "read again", idR, "src_b", "name=b-1", "hostname=h1.example.test", "serial_number=SNB-1", "system_uuid=")
	s.splIs(t, "read again", idS, "src_b", "name=b-2", "hostname=h2.example.test", "system_uuid=uuid-2", "serial_number=")
	if got := s.splServers(t); len(got) != 3 || got["b-1"] != idR || got["b-2"] != idS {
		t.Errorf("the servers: %v", got)
	}
}

// [REQ-1934]
// A person gave a key line to the wrong object when the split was refused for it. Nothing is lost by it: reading both sources again leaves every record with an object and
// every value in the KG. It is corrected over REST: the two are decided to be the same again, merged, and the merge is reverted with the line given to the other object.
func TestSplAWrongKeyAssignmentIsCorrectedByMergingAndSplittingAgainWithNothingChangedInTheSource(t *testing.T) {
	s := splUpTwoKeys(t)
	s.a.set("/servers", splServerA("a-9", "SN-9", "192.0.2.99"))
	s.b.set("/servers", splServerB2("b-1", "", "RF-1", "192.0.2.10", "h1.example.test", "SNB-1"), splServerB2("b-2", "uuid-2", "", "192.0.2.10", "h2.example.test", ""))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idR := ids["b-2"], ids["b-1"]
	candidate := s.splCandidate(t, idS, idR)
	s.splDecide(t, candidate, "same", idS)
	s.splApplied(t, "merge", 1)
	s.b.set("/servers", splServerB2("b-1", "", "RF-1b", "192.0.2.10", "h1.example.test", "SNB-1"), splServerB2("b-2", "uuid-2", "", "192.0.2.10", "h2.example.test", ""))
	s.splRunClean(t, "src_b", "source_conflict")
	s.splRevert(t, idR)
	var lines []map[string]any
	splWait(t, "the split is told as refused with its lines", func() {
		s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-scans:rescan", splKeyOf("rescan"), `{"object_type":"PhysicalServer"}`)
	}, func() bool { lines = s.splKeyLines(t, candidate); return len(lines) > 0 })

	// asked again without the lines, the revert is refused with them and does not answer that nothing changed
	if a := s.splRevertWith(t, idR, ""); a.status != http.StatusUnprocessableEntity || !strings.Contains(a.text, "key_assignments") || !strings.Contains(a.text, fmt.Sprint(lines[0]["line"])) {
		t.Errorf("the revert asked again without the lines: %d %s", a.status, a.text)
	}
	// the candidate list tells the state and the problems, as the read of one does
	list := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates?limit=50", "", "")
	found := false
	items, _ := irwAt(list.doc, "data").([]any)
	for _, x := range items {
		m, _ := x.(map[string]any)
		if m["candidate_id"] != candidate {
			continue
		}
		found = true
		if m["apply_state"] != "blocked" || !strings.Contains(fmt.Sprint(m["problems"]), "key_origin_unclear") {
			t.Errorf("the candidate in the list: %v", m)
		}
		if strings.Contains(fmt.Sprint(m["problems"]), "key_lines") || strings.Contains(fmt.Sprint(m["problems"]), "kl-") {
			t.Errorf("the list carries the key lines: %v", m["problems"])
		}
	}
	if !found {
		t.Fatalf("the candidate is not in the list: %s", list.text)
	}

	// the line is given to the wrong object: the split goes through
	line := fmt.Sprint(lines[0]["line"])
	if a := s.splRevertWith(t, idR, fmt.Sprintf(`[{"line":%q,"keeps":%q}]`, line, idS)); a.status != http.StatusCreated {
		t.Fatalf("the revert with the key assignments: %d %s", a.status, a.text)
	}
	s.splApplied(t, "split", 1)
	// the record of b-1 now stands for two objects: the run says it (identity_conflict), and nothing is lost
	s.splRunClean(t, "src_b", "identity_conflict", "source_conflict")
	s.splRunClean(t, "src_a", "identity_conflict", "source_conflict")
	for name, id := range map[string]string{"b-1": idR, "b-2": idS} {
		_ = name
		if o := s.splGet(t, id); o.status != http.StatusOK {
			t.Errorf("the object %s after the wrong assignment: %d", id, o.status)
		}
	}
	if got := s.splKeyOfRecord(t, "b-1"); got == "" {
		t.Errorf("the record b-1 stands under no object")
	}
	t.Logf("after the wrong assignment: %v", s.splServers(t))

	// corrected, with nothing changed in the source: decided to be the same again and merged. The detail of the candidate lists every key line of the merge with the object that
	// gets it by the merge, and the line that was given wrongly is there with the survivor as its owner.
	s.splDecide(t, s.splCandidate(t, idS, idR), "same", idS)
	s.splApplied(t, "merge", 2)
	all := s.splAllLines(t, s.splCandidate(t, idS, idR))
	if len(all) < 3 {
		t.Fatalf("the key lines of the merge: %v", all)
	}
	owners := map[string]int{}
	var wrong map[string]any
	for _, l := range all {
		if strings.Contains(fmt.Sprint(l), "uuid-2") || strings.Contains(fmt.Sprint(l), "RF-1") || strings.Contains(fmt.Sprint(l), "SNB-1") {
			t.Errorf("a key line tells a value: %v", l)
		}
		if key, _ := l["key"].(string); key == "unknown" || (key == "" && l["key_reason"] != "value_gone") {
			t.Errorf("a key line has no name and no reason: %v", l)
		}
		if l["line"] == line {
			wrong = l
			if l["key"] != "redfish_system_id" {
				t.Errorf("the line given wrongly is the key %v, wanted redfish_system_id", l["key"])
			}
		}
		owners[fmt.Sprint(l["owner"])]++
	}
	if wrong == nil || wrong["owner"] != idS || owners[idR] == 0 {
		t.Fatalf("the line given wrongly is %v in %v", wrong, all)
	}
	if a := s.splRevertWith(t, idR, fmt.Sprintf(`[{"line":%q,"keeps":%q},{"line":%q,"keeps":%q}]`, line, idR, line, idS)); a.status != http.StatusUnprocessableEntity {
		t.Errorf("a line given twice: %d %s", a.status, a.text)
	}
	if a := s.splRevertWith(t, idR, `[{"line":"kl-0000000000000000","keeps":"`+idR+`"}]`); a.status != http.StatusUnprocessableEntity {
		t.Errorf("a line that is not of the merge: %d %s", a.status, a.text)
	}
	if a := s.splRevertWith(t, idR, fmt.Sprintf(`[{"line":%q,"keeps":"obj_0123456789abcdef0123456789abcdef"}]`, line)); a.status != http.StatusUnprocessableEntity {
		t.Errorf("a line given to a third object: %d %s", a.status, a.text)
	}
	if a := s.splRevertWith(t, idR, fmt.Sprintf(`[{"line":%q,"keeps":%q}]`, line, idR)); a.status != http.StatusCreated {
		t.Fatalf("the corrected revert: %d %s", a.status, a.text)
	}
	s.splApplied(t, "split", 2)
	s.splRunClean(t, "src_b")
	s.splRunClean(t, "src_a")
	s.splIs(t, "corrected", idR, "src_b", "name=b-1", "hostname=h1.example.test", "serial_number=SNB-1", "system_uuid=")
	s.splIs(t, "corrected", idS, "src_b", "name=b-2", "hostname=h2.example.test", "system_uuid=uuid-2", "serial_number=")
}

// splAllLines are the key lines of the merge of a candidate, as the read of the candidate lists them.
func (s *splServer) splAllLines(t *testing.T, candidate string) []map[string]any {
	t.Helper()
	a := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", "")
	var out []map[string]any
	list, _ := irwAt(a.doc, "data", "key_lines").([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		out = append(out, m)
	}
	return out
}

// splKeyOfRecord is the object a record of src_b stands under, by the id of the object its values name: the id of the server that shows the name.
func (s *splServer) splKeyOfRecord(t *testing.T, name string) string {
	t.Helper()
	return s.splServers(t)[name]
}
