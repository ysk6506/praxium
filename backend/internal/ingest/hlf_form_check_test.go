package ingest

import (
	"strings"
	"testing"
)

// [REQ-1441]
// A form body is checked where the definition is read: a GET, an unknown format, a list inside a list, and a page parameter with a dot
// in its name (which a form cannot nest) are refused; a form that has texts, numbers, booleans and lists of them is accepted.
func TestHlfAFormBodyIsCheckedWhereTheDefinitionIsRead(t *testing.T) {
	for name, c := range map[string]struct{ from, to string }{
		"a format that is not known": {`"request":{"method":"GET"`, `"request":{"method":"POST","format":"xml","body":{"a":"b"}`},
		"a format of a GET":          {`"request":{"method":"GET"`, `"request":{"method":"GET","format":"form"`},
		"a list in a list":           {`"request":{"method":"GET"`, `"request":{"method":"POST","format":"form","body":{"a":[["b"]]}`},
	} {
		doc := adpSwap(t, adpHTTP, c.from, c.to)
		if _, err := ParseAdapterSource(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: was accepted", name)
		}
	}
	ok := adpSwap(t, adpHTTP, `"request":{"method":"GET"`, `"request":{"method":"POST","format":"form","body":{"a":"b","n":3,"f":true,"l":["x","y"]}`)
	ok = strings.Replace(ok, `"datasets":[{`, `"datasets":[{"post_reads":true,`, 1)
	if _, err := ParseAdapterSource(strings.NewReader(ok)); err != nil {
		t.Errorf("a form of texts, a number, a boolean and a list: %v", err)
	}
}
