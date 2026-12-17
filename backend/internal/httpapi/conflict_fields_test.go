package httpapi_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

// [REQ-1864]
func TestChangedSinceListsTheValuesThatDifferBetweenTheRevisionReadAndTheCurrentOne(t *testing.T) {
	revs := []definitions.Revision{
		{ItemID: "item-1", RevNo: 1, Body: json.RawMessage(`{"a":1,"b":{"x":1,"y":2},"list":[1,2]}`)},
		{ItemID: "item-1", RevNo: 2, Body: json.RawMessage(`{"a":1,"b":{"x":1,"y":3},"list":[1,2],"c":true}`)},
		{ItemID: "item-1", RevNo: 3, Body: json.RawMessage(`{"a":1,"b":{"x":1,"y":2},"list":[1,2]}`)},
	}
	cases := []struct {
		name    string
		sent    string
		current int64
		want    []string // nil is "cannot tell"
	}{
		{"two values", `"r1"`, 2, []string{"/b/y", "/c"}},
		{"a weak tag and a list of tags name the first", `W/"r1", "r9"`, 2, []string{"/b/y", "/c"}},
		{"back to the same document: nothing differs", `"r1"`, 3, []string{}},
		{"a tag that is no revision of the item", `"r9"`, 3, nil},
		{"a tag that is no revision at all", `"abc"`, 3, nil},
		{"a current revision the item does not have", `"r1"`, 9, nil},
	}
	for _, c := range cases {
		got := httpapi.ChangedSince(revs, c.sent, c.current)
		if (got == nil) != (c.want == nil) || !slices.Equal(got, c.want) {
			t.Errorf("%s: got %#v, want %#v", c.name, got, c.want)
		}
	}
}
