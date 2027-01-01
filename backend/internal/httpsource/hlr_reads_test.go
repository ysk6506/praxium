package httpsource

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// hlrReadDoc is the source of two datasets that share a read: one of the systems and one of the controllers, the fourth step.
func hlrReadDoc(readFields, datasets string) string {
	doc := hlrDoc(`,"follow_scope":"origin"`, datasets)
	return strings.Replace(doc, `"id":"rd_storage",`, `"id":"rd_storage",`+readFields, 1)
}

// hlrWithout is hlrServer with one resource that is not there.
func hlrWithout(path string) func(int, hsRequest) hsReply {
	return func(n int, r hsRequest) hsReply {
		if r.hsPath() == hlrRoot+path {
			return hsStatus(404)
		}
		return hlrServer(n, r)
	}
}

// hlrEnds reads the datasets of a source with one reader and gives the end of each.
func hlrEnds(t *testing.T, g *hsRig) []ingest.Completeness {
	t.Helper()
	var ends []ingest.Completeness
	for _, ds := range g.hsDef.Datasets {
		pages, err := g.hsReadDS(ds, ingest.PageOptions{})
		if err != nil {
			t.Fatalf("%s: %v", ds.ID, err)
		}
		ends = append(ends, pages[len(pages)-1].End)
	}
	return ends
}

// [REQ-1458]
// The limit of a read counts the requests of all its steps, and the judgement of a dataset carries on from the steps before it: what is missed at a
// deep step leaves the dataset of an earlier step complete, and what is missed at an early step makes both what was seen.
func TestHlrTheLimitAndTheJudgementOfAReadGoByItsSteps(t *testing.T) {
	both := hlrSystemDS + `,` + hlrControllerDS
	skip := func(doc string) string {
		return strings.ReplaceAll(doc, `"follow":"{from.href}"}`, `"follow":"{from.href}","on_not_found":"skip"}`)
	}

	limited := hlrEnds(t, hsNew(t, hlrReadDoc(`"max_requests":3,`, both), hlrServer))
	if !limited[0].Complete {
		t.Errorf("the systems take three requests, as many as the read may send: %+v", limited[0])
	}
	if limited[1].Complete || !strings.Contains(limited[1].Reason, "max_requests") {
		t.Errorf("the controllers take more requests of the same read: %+v", limited[1])
	}

	deep := hlrEnds(t, hsNew(t, skip(hlrReadDoc("", both)), hlrWithout("/Systems/S2/Storage/C1")))
	if !deep[0].Complete || deep[0].SeenOnly {
		t.Errorf("a resource missed at the fourth step touched the dataset of the second: %+v", deep[0])
	}
	if deep[1].Complete {
		t.Errorf("the dataset of the step that missed a resource: %+v", deep[1])
	}

	early := hlrEnds(t, hsNew(t, skip(hlrReadDoc("", both)), hlrWithout("/Systems/S2")))
	for i, end := range early {
		if end.Complete {
			t.Errorf("dataset %d after a resource missed at the second step: %+v", i, end)
		}
	}
}

// [REQ-1459]
// The rule of a shared read for incremental datasets: a dataset of a later step is read whole, so the definition refuses a cursor on it, and the
// cursor of a dataset of the first step goes on its own request only: the other dataset of the read is read whole.
func TestHlrTheCursorOfOneDatasetOfAReadDoesNotCutTheOthers(t *testing.T) {
	cursor := func(dataset string) string {
		return strings.Replace(dataset, `"natural_key"`,
			`"receive_mode":"incremental","incremental":{"cursor":"name","kind":"time","param":"since"},"natural_key"`, 1)
	}
	_, err := ingest.ParseAdapterSource(strings.NewReader(hlrReadDoc("", hlrSystemDS+`,`+cursor(hlrControllerDS))))
	if de, ok := ingest.DefinitionErrorsOf(err); !ok || !strings.Contains(de.Error(), "is read whole") {
		t.Errorf("a cursor on a dataset of the fourth step: %v", err)
	}

	first := strings.Replace(hlrSystemDS, `"step":"system"`, `"step":"systems"`, 1)
	g := hsNew(t, hlrReadDoc("", cursor(first)+`,`+hlrControllerDS), hlrServer)
	var controllers []string
	for i, ds := range g.hsDef.Datasets {
		pages, err := g.hsReadDS(ds, ingest.PageOptions{Since: "2030-01-01T00:00:00Z"})
		if err != nil {
			t.Fatalf("%s: %v", ds.ID, err)
		}
		if i == 1 {
			controllers = hlrRows(pages, "id", "name")
		}
	}
	if want := []string{"C1|controller of S1", "C1|controller of S2"}; !reflect.DeepEqual(controllers, want) {
		t.Errorf("the dataset that is not incremental: %v, want %v", controllers, want)
	}
	var since []string
	for _, r := range g.hsSrv.hsSeen {
		if strings.Contains(r.hsURL, "since=") {
			since = append(since, r.hsURL)
		}
	}
	if len(since) != 1 || !strings.Contains(since[0], "/Systems?") {
		t.Errorf("the cursor goes on the one request of the dataset that has it: %v", since)
	}
}
