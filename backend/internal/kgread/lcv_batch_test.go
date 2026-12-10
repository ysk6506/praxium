package kgread_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/query"
)

// batch-get of the use case over a reader that has no read of many objects (REQ-1306, ADR-0223): one get for each id, the objects of one answer, the ids that are
// none in not_found, and what is read counted for the hour. Every helper starts with lcv.

// [REQ-1306]
func TestLcvBatchGetOverAReaderWithoutABatchReadAsksEachIdOnce(t *testing.T) {
	w := newWorld(t)
	gone := "obj_" + strings.Repeat("0", 26)
	ans, p := w.svc.AskBatchGet(context.Background(), w.req("main-kg"), body(`{"object_ids":["`+gone+`","`+w.rackID()+`","`+w.rackID()+`"],"include":["attributes"]}`))
	if p != nil {
		t.Fatal(p)
	}
	if len(ans.Data.Items) != 1 || ans.Data.Items[0].Object.ObjectID != w.rackID() || len(ans.Data.NotFound) != 1 || ans.Data.NotFound[0] != gone {
		t.Errorf("%+v", ans.Data)
	}
	if ans.Count != 1 || len(ans.Reads) != 1 {
		t.Errorf("one object was read: count %d, reads %v", ans.Count, ans.Reads)
	}
	if len(w.reads.who) != 2 {
		t.Errorf("the reader was asked %d times for two ids", len(w.reads.who))
	}
}

// [REQ-1306]
func TestLcvBatchGetRefusesWhatItCannotRead(t *testing.T) {
	w := newWorld(t)
	var ids []string
	for i := 0; i <= query.MaxBatchGet; i++ {
		ids = append(ids, fmt.Sprintf(`"obj_%026d"`, i))
	}
	for name, in := range map[string]string{
		"more than the most":   `{"object_ids":[` + strings.Join(ids, ",") + `]}`,
		"no id":                `{"object_ids":[]}`,
		"an empty id":          `{"object_ids":[""]}`,
		"no field":             `{}`,
		"a field that is none": `{"object_ids":["` + rackID + `"],"colour":1}`,
	} {
		if _, p := w.svc.AskBatchGet(context.Background(), w.req("main"), body(in)); p == nil || !strings.HasPrefix(p.Code, "invalid_input.") {
			t.Errorf("%s: %+v", name, p)
		}
	}
	if len(w.reads.who) != 0 {
		t.Errorf("a refused batch reached the reader %d times", len(w.reads.who))
		if _, p := w.svc.AskBatchGet(context.Background(), w.req("no-such-kg"), body(`{"object_ids":["`+rackID+`"]}`)); p == nil || p.Code != "not_found.resource" {
			t.Errorf("a KG that is not there: %+v", p)
		}
	}
}
