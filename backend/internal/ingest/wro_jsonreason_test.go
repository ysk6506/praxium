package ingest

import (
	"encoding/json"
	"strings"
	"testing"
)

// [REQ-1814]
// A line of JSON lines that is not JSON says why in one phrase with the place in the line, once: the code of the parser and then the words, never the code
// twice, and none of the text of the line (it may hold a value of the source).
func TestWroABrokenLineOfJSONNamesWhereItBreaks(t *testing.T) {
	lines := []string{
		`{"serial":"s1"}`,
		`{"serial": "secret-value-1",}`,
		`not json`,
		`{"serial":"secret-value-2"`,
		`{"serial":"a"} {"serial":"secret-value-3"}`,
		`[1,2,"secret-value-4"]`,
	}
	tab := ParseLimited(adpDataset(ParserJSONLines), []byte(strings.Join(lines, "\n")+"\n"), 0)
	want := map[int][]string{
		2: {"at byte "},
		3: {"at byte 2"},
		4: {"ends before it is complete, at byte " + "26"},
		5: {"more than one JSON value", "after byte 15"},
		6: {"a record is an object, not an array"},
	}
	if len(tab.Unreadable) != len(want) {
		t.Fatalf("%d lines could not be read: %+v", len(tab.Unreadable), tab.Unreadable)
	}
	for _, u := range tab.Unreadable {
		reason := unreadableReason(u)
		if u.Reason != ReasonInvalidJSON || !strings.HasPrefix(reason, "invalid_json: ") || strings.Count(reason, "invalid_json") != 1 {
			t.Errorf("line %d: %q", u.Line, reason)
		}
		for _, part := range want[u.Line] {
			if !strings.Contains(reason, part) {
				t.Errorf("line %d lacks %q: %q", u.Line, part, reason)
			}
		}
		if strings.Contains(reason, "secret-value") {
			t.Errorf("line %d holds the text of the line: %q", u.Line, reason)
		}
		sample := LineSampleOf(StageProblem{Kind: ProblemUnreadable, Line: u.Line, Reason: reason})
		if sample.Code != "invalid_json" || sample.Text != reason {
			t.Errorf("the sample of line %d: %+v", u.Line, sample)
		}
	}
}

// [REQ-1814]
// The words that say why a value is no JSON object when the decoder gives no place are still a phrase.
func TestWroTheWordsOfAJSONFailureHaveAFallback(t *testing.T) {
	if got := jsonFailure(json.Unmarshal([]byte("1"), new(map[string]any)), nil, 1); !strings.Contains(got, "not a number") {
		t.Errorf("a number: %q", got)
	}
	if got := jsonFailure(nil, nil, 0); got != "the line is not valid JSON" {
		t.Errorf("no decoder: %q", got)
	}
}
