package httpsource

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The tests of an array of texts that opens into records: a column reads the element itself with "." (ADR-0239). Every helper here
// begins with hlp.

// [REQ-1445]
// The elements of an array of texts are records, each with the outer record's id; a record with an empty array gives none, and an
// element that is no object is still refused where no column reads it.
func TestHlpAnArrayOfTextsIsOpenedIntoRecords(t *testing.T) {
	doc := hsDoc("", "", "", "")
	doc = strings.Replace(doc, `"records_path":"items"`, `"records_path":"items[*].networks"`, 1)
	doc = strings.Replace(doc, `"columns":[{"name":"serial"},{"name":"rack","paths":["location.rack"]}]`, `"columns":[{"name":"serial","paths":["."]},{"name":"rack","paths":["^.id"]}]`, 1)
	g := hsNew(t, doc, func(n int, r hsRequest) hsReply {
		return hsJSON(`{"items":[{"id":"vm1","networks":["/net/a","/net/b"]},{"id":"vm2","networks":[]},{"id":"vm3","networks":["/net/c"]}]}`)
	})
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range pages {
		for _, r := range p.Rows {
			got = append(got, r.Fields["rack"]+"="+r.Fields["serial"])
		}
	}
	if want := []string{"vm1=/net/a", "vm1=/net/b", "vm3=/net/c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the rows %v, want %v", got, want)
	}

	// Without a column that reads the element itself, an element that is a text is the shape of the answer being wrong.
	plain := strings.Replace(doc, `"paths":["."]`, `"paths":["name"]`, 1)
	g2 := hsNew(t, plain, func(n int, r hsRequest) hsReply {
		return hsJSON(`{"items":[{"id":"vm1","networks":["/net/a"]}]}`)
	})
	if _, err := g2.hsRead(ingest.PageOptions{}); err == nil {
		t.Error("an element that is a text was read as a record by no column that reads it")
	}
}

// [REQ-1446]
// A column that reads a link of a Redfish-shaped answer ("@odata.id") keeps the last segment of it, in lower case, as its text.
func TestHlpAColumnTransformsTheTextItReads(t *testing.T) {
	doc := hsDoc("", "", "", "")
	doc = strings.Replace(doc, `"records_path":"items"`, `"records_path":"Members"`, 1)
	doc = strings.Replace(doc, `{"name":"serial"}`, `{"name":"serial","paths":["[\"@odata.id\"]"],"transform":["last_segment","lower"]}`, 1)
	g := hsNew(t, doc, func(n int, r hsRequest) hsReply {
		return hsJSON(`{"Members":[{"@odata.id":"/redfish/v1/Systems/SYS-A1"},{"@odata.id":"/redfish/v1/Systems/SYS-B2/"}]}`)
	})
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hsSerials(pages), []string{"sys-a1", "sys-b2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}
