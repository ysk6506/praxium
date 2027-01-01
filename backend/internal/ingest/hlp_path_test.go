package ingest

import (
	"encoding/json"
	"strings"
	"testing"
)

// The tests of the key of a filter [?key=value] that is a path inside the element, and of the most steps a path may have
// (ADR-0239). Every helper here begins with hlp.

func hlpDecode(t *testing.T, text string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// [REQ-1442]
// A bare key of a filter is a path: the element is picked by a value under it, however deep. A key in quotes is one key with its
// dots, as it is written everywhere else in the grammar.
func TestHlpAFilterKeyIsAPathInsideTheElement(t *testing.T) {
	doc := hlpDecode(t, `{"ids":[{"type":"mac","ref":{"id":"aa"},"v":"one"},{"type":"ip","ref":{"id":"bb"},"v":"two"},{"a.b":"dotted","v":"three"},{"list":[{"k":"x"}],"v":"four"}]}`)
	cases := map[string]string{
		"ids[?ref.id=bb].v":        "two",
		`ids[?"a.b"=dotted].v`:     "three",
		"ids[?list.0.k=x].v":       "four",
		"ids[?type=mac].v":         "one",
		`ids[?"ref.id"=aa].v`:      "",
		"ids[?ref.id=missing].v":   "",
		"ids[?ref.id.deeper=bb].v": "",
	}
	for text, want := range cases {
		p, err := ParsePath(text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		got, ok := p.Pick(doc)
		if got != want || ok != (want != "") {
			t.Errorf("%s: %q %v, want %q", text, got, ok, want)
		}
	}
	p, _ := ParsePath("ids[?ref.id=bb]")
	if want := (Path{"ids", filterMark + "ref" + filterKeySep + "id" + "\x00bb"}); len(p) != 2 || p[1] != want[1] {
		t.Errorf("the step is %q", p)
	}
}

// [REQ-1442] [REQ-1443]
// A key that has an empty step or a mark of the grammar is refused with a reason, and a path or a key that is longer than the limit is too.
func TestHlpAKeyOfAFilterAndALongPathAreRefused(t *testing.T) {
	long := strings.Repeat("a.", MaxPathSteps) + "a"
	deepKey := "x[?" + strings.Repeat("k.", MaxFilterKeySteps) + "k=v]"
	for _, text := range []string{"a[?x..y=1]", "a[?.x=1]", "a[?x.=1]", long, deepKey, "a[?x\x01y=1]"} {
		if _, err := ParsePath(text); err == nil {
			t.Errorf("%q was read", text)
		}
	}
	if _, err := ParsePath(strings.Repeat("a.", MaxPathSteps-1) + "a"); err != nil {
		t.Errorf("a path of %d steps is refused: %v", MaxPathSteps, err)
	}
}

// [REQ-1443]
// A definition whose column path is longer than a path may be, or whose filter has a longer key, is a definition error at that column; a key of as
// many steps as it may have is read.
func TestHlpADefinitionWithAPathOverTheLimitsIsADefinitionError(t *testing.T) {
	long := strings.Repeat("a.", MaxPathSteps) + "a"
	key := func(steps int) string { return "a[?" + strings.Repeat("k.", steps-1) + "k=v]" }
	column := func(path string) error {
		_, err := ParseAdapterSource(strings.NewReader(adpSwap(t, adpHTTP, `"location.rack"`, `"`+path+`"`)))
		return err
	}
	for _, path := range []string{long, key(MaxFilterKeySteps + 1)} {
		de, ok := DefinitionErrorsOf(column(path))
		if !ok || len(de.List) != 1 || de.List[0].Pointer != "/datasets/0/columns/1/paths/0" {
			t.Errorf("%q: %v", path, column(path))
		}
	}
	if err := column(key(MaxFilterKeySteps)); err != nil {
		t.Errorf("a key of %d steps is refused: %v", MaxFilterKeySteps, err)
	}
	if MaxPathSteps != 32 || MaxFilterKeySteps != 8 {
		t.Errorf("the limits are %d and %d", MaxPathSteps, MaxFilterKeySteps)
	}
}

// [REQ-1445]
// The path "." is the element itself, where the records are the elements of an array; elsewhere it is no path, as it never was.
func TestHlpTheDotPathIsTheElementItself(t *testing.T) {
	cp, err := ParseColumnPath(SelfPath, true)
	if err != nil || cp.Up || len(cp.Path) != 0 {
		t.Fatalf("%+v %v", cp, err)
	}
	if got, ok := cp.Pick("text", nil); got != "text" || !ok {
		t.Errorf("the element %q %v", got, ok)
	}
	if _, ok := cp.Pick(map[string]any{"a": "b"}, nil); ok {
		t.Error("an object was taken for a text")
	}
	if _, err := ParseColumnPath(SelfPath, false); err == nil {
		t.Error(". was read where no array is opened")
	}
}
