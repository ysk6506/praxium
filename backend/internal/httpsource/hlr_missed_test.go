package httpsource

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The tests of what a step before the step of a dataset did not read: the dataset says so, however far down it is. A dataset that is taken for complete
// closes what it did not see.

// hlrFarm is a source of n systems, each with one storage and one controller; broken is what the resource of a system answers in place of it.
func hlrFarm(n int, broken map[int]hsReply) func(int, hsRequest) hsReply {
	link := func(p string) string { return `{"@odata.id":"` + hlrRoot + p + `"}` }
	return func(_ int, r hsRequest) hsReply {
		path := strings.TrimPrefix(r.hsPath(), hlrRoot)
		if path == "/Systems" {
			var members []string
			for i := 1; i <= n; i++ {
				members = append(members, link("/Systems/S"+strconv.Itoa(i)))
			}
			return hsJSON(`{"Members":[` + strings.Join(members, ",") + `]}`)
		}
		name, rest, _ := strings.Cut(strings.TrimPrefix(path, "/Systems/S"), "/")
		i, err := strconv.Atoi(name)
		if err != nil {
			return hsStatus(404)
		}
		switch rest {
		case "":
			if reply, ok := broken[i]; ok {
				return reply
			}
			return hsJSON(`{"Id":"S` + name + `","Storage":` + link("/Systems/S"+name+"/Storage") + `}`)
		case "Storage":
			return hsJSON(`{"Members":[` + link("/Systems/S"+name+"/Storage/C1") + `]}`)
		case "Storage/C1":
			return hsJSON(`{"Id":"C1","Name":"controller of S` + name + `"}`)
		}
		return hsStatus(404)
	}
}

// hlrControllers reads the dataset of the controllers, the fourth step, of a farm, passing over a resource that is not there.
func hlrControllers(t *testing.T, farm func(int, hsRequest) hsReply) (rows []string, end ingest.Completeness) {
	t.Helper()
	doc := strings.ReplaceAll(hlrDoc(`,"follow_scope":"origin"`, hlrControllerDS), `"follow":"{from.href}"}`, `"follow":"{from.href}","on_not_found":"skip"}`)
	pages, err := hsNew(t, doc, farm).hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return hlrRows(pages, "id", "name"), pages[len(pages)-1].End
}

// [REQ-1458]
// A resource that is not there two steps before the step of a dataset is a resource the dataset did not see: it is read as what was seen, and as not
// complete where more than 5% and more than 3 of the values of that step were missed.
func TestHlrAResourceMissedTwoStepsBeforeIsNotCompleteness(t *testing.T) {
	gone := hsStatus(404)
	rows, end := hlrControllers(t, hlrFarm(2, map[int]hsReply{2: gone}))
	if want := []string{"C1|controller of S1"}; !reflect.DeepEqual(rows, want) {
		t.Errorf("%v, want %v", rows, want)
	}
	if end.Complete || !end.SeenOnly || !strings.Contains(end.Reason, "steps before") {
		t.Errorf("one system of two was not read: %+v", end)
	}
	_, end = hlrControllers(t, hlrFarm(5, map[int]hsReply{1: gone, 2: gone, 3: gone, 4: gone}))
	if end.Complete || end.SeenOnly || !strings.Contains(end.Reason, "distinct values of a step before") {
		t.Errorf("four systems of five were not read: %+v", end)
	}
	if _, end = hlrControllers(t, hlrFarm(2, nil)); !end.Complete {
		t.Errorf("a farm that gave everything: %+v", end)
	}
}

// [REQ-1458]
// The resources of a step before that all answer with no record leave the dataset as what was seen, as the answers of its own step do (ADR-0117).
func TestHlrAnswersWithNoRecordTwoStepsBeforeAreNotCompleteness(t *testing.T) {
	none := hsReply{hsStatus: 204}
	rows, end := hlrControllers(t, hlrFarm(4, map[int]hsReply{1: none, 2: none, 3: none, 4: none}))
	if len(rows) != 0 || end.Complete || !end.SeenOnly || !strings.Contains(end.Reason, "were empty") {
		t.Errorf("no system answered with a record: %v %+v", rows, end)
	}
	// A few empty answers beside others are the normal case of a value that has nothing below it.
	if _, end = hlrControllers(t, hlrFarm(4, map[int]hsReply{4: none})); !end.Complete {
		t.Errorf("one system of four has nothing below it: %+v", end)
	}
}

// [REQ-1458]
// A value of a batch of a step before that no record of the answer is for was not seen, so neither was what is under it.
func TestHlrAValueOfABatchWithNoRecordTwoStepsBeforeIsNotCompleteness(t *testing.T) {
	doc := `{"version":1,"id":"` + hsSource + `","adapter":"http","connection":{"base_url":"https://api.example.test` + hlrRoot + `","requests_per_second":1000,"auth":{"kind":"none"}},"datasets":[` +
		`{"id":"ds_part","steps":[{"id":"systems","request":{"path":"/Systems"},"items":"Members"},` +
		`{"id":"detail","from":{"values":{"id":"Id"},"batch":{"size":10,"match":"Id"}},"request":{"path":"/Details","query":{"ids":"{from.id}"}},"items":"Members"},` +
		`{"id":"part","from":{"values":{"part":"Part"}},"request":{"path":"/Parts/{from.part}"}}],` +
		`"natural_key":["id"],"columns":[{"name":"id","paths":["Id"]}]}]}`
	farm := func(answered ...string) func(int, hsRequest) hsReply {
		return func(_ int, r hsRequest) hsReply {
			switch path := strings.TrimPrefix(r.hsPath(), hlrRoot); {
			case path == "/Systems":
				return hsJSON(`{"Members":[{"Id":"S1"},{"Id":"S2"}]}`)
			case path == "/Details":
				var members []string
				for _, id := range answered {
					members = append(members, `{"Id":"`+id+`","Part":"P-`+id+`"}`)
				}
				return hsJSON(`{"Members":[` + strings.Join(members, ",") + `]}`)
			default:
				return hsJSON(`{"Id":"` + strings.TrimPrefix(path, "/Parts/") + `"}`)
			}
		}
	}
	read := func(answered ...string) ingest.Completeness {
		pages, err := hsNew(t, doc, farm(answered...)).hsRead(ingest.PageOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return pages[len(pages)-1].End
	}
	if end := read("S1"); end.Complete || !end.SeenOnly || !strings.Contains(end.Reason, "had no record") {
		t.Errorf("the batch answered one system of two: %+v", end)
	}
	if end := read("S1", "S2"); !end.Complete {
		t.Errorf("the batch answered both: %+v", end)
	}
}
