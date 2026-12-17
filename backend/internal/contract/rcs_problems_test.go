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
	if got := MessageOf("not_found.resource", map[string]any{"resource": "object", "id": "obj_1"}); got != "The object obj_1 does not exist, or you may not read it." {
		t.Errorf("message = %q", got)
	}
	if got := MessageOf("not_found.resource", map[string]any{"resource": "object"}); got != "The object does not exist, or you may not read it." {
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

// [REQ-1864] changed_fields is a statement: a list is what differs, an empty list is "nothing differs", and no member is "the server cannot tell". It is in a 412 only.
func TestChangedFieldsIsLeftOutWhenTheServerCannotTell(t *testing.T) {
	params := map[string]any{"current_etag": `"r2"`}
	member := func(code string, changed []string) (any, bool) {
		raw, err := json.Marshal(NewErrorAnswer(code, params, "tr-1", nil, changed))
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		v, ok := doc["changed_fields"]
		return v, ok
	}
	if _, told := member("conflict.version_mismatch", nil); told {
		t.Error("a 412 that cannot tell what changed has no changed_fields")
	}
	if v, told := member("conflict.version_mismatch", []string{}); !told || len(v.([]any)) != 0 {
		t.Errorf("an empty list is told as it is: %v %v", v, told)
	}
	if v, told := member("conflict.version_mismatch", []string{"/a", "/b/c"}); !told || len(v.([]any)) != 2 {
		t.Errorf("the pointers are told: %v %v", v, told)
	}
	if _, told := member("not_found.resource", []string{"/a"}); told {
		t.Error("only a 412 has changed_fields")
	}
}
