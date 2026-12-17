package contract

import (
	"encoding/json"
	"strings"
	"testing"
)

// [REQ-1864]
func TestEveryCodeOfTheCatalogueSaysWhatHappenedAndWhatToDo(t *testing.T) {
	for _, p := range ProblemCodes() {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var entry map[string]any
		if err := json.Unmarshal(raw, &entry); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"message", "fix"} {
			if s, _ := entry[key].(string); strings.TrimSpace(s) == "" {
				t.Errorf("%s has no %s", p.Code, key)
			}
		}
		text, ok := problemTexts[p.Code]
		if !ok {
			t.Errorf("%s has no words in problemTexts", p.Code)
			continue
		}
		for _, sentence := range []string{text.Message, text.Fix} {
			for _, m := range braced.FindAllStringSubmatch(sentence, -1) {
				found := false
				for _, key := range problemParams[p.Code] {
					found = found || key == m[1]
				}
				if !found {
					t.Errorf("%s: the sentence %q names {%s}, which is not a key of its params", p.Code, sentence, m[1])
				}
			}
		}
	}
	for code := range problemTexts {
		if _, ok := LookupProblem(code); !ok {
			t.Errorf("problemTexts has words for %s, which is not in the catalogue", code)
		}
	}
}

// [REQ-1864]
func TestTheWordsOfAProblemTakeTheParamsAndNeverHaveAHole(t *testing.T) {
	if got := MessageOf("not_found.resource", map[string]any{"resource": "object", "id": "obj_1"}); got != "No object obj_1 is visible to you." {
		t.Errorf("message = %q", got)
	}
	if got := MessageOf("not_found.resource", map[string]any{"resource": "object"}); got != "No object is visible to you." {
		t.Errorf("message without an id = %q", got)
	}
	if got := FixOf("rate_limited.requests", map[string]any{"retry_after_seconds": 5}); !strings.Contains(got, "Wait 5 seconds") {
		t.Errorf("fix = %q", got)
	}
	if got := MessageOf("invalid_input.field", map[string]any{"message": "shape \"wide\" is not summary or items"}); got != "shape \"wide\" is not summary or items" {
		t.Errorf("the sentence of the problem itself is kept: %q", got)
	}
	for code := range problemTexts {
		for _, s := range []string{MessageOf(code, nil), FixOf(code, nil)} {
			if strings.ContainsAny(s, "{}") || strings.Contains(s, "  ") || strings.TrimSpace(s) == "" {
				t.Errorf("%s: %q has a hole", code, s)
			}
		}
	}
}
