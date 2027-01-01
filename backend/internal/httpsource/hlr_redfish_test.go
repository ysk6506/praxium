package httpsource

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The tests of the steps of a read (ADR-0239) on a synthetic source shaped like a server management API: a collection whose members are
// links, a resource that links to its parts, and so on four levels deep. Every helper here begins with hlr.

const hlrRoot = "/redfish/v1"

// hlrServer answers the resources of two systems, each with one storage controller that has two drives.
func hlrServer(n int, r hsRequest) hsReply {
	link := func(p string) string { return `{"@odata.id":"` + hlrRoot + p + `"}` }
	switch r.hsPath() {
	case hlrRoot + "/Systems":
		return hsJSON(`{"Members":[` + link("/Systems/S1") + `,` + link("/Systems/S2") + `]}`)
	case hlrRoot + "/Systems/S1", hlrRoot + "/Systems/S2":
		id := r.hsPath()[len(hlrRoot+"/Systems/"):]
		return hsJSON(`{"Id":"` + id + `","Name":"system ` + id + `","Storage":` + link("/Systems/"+id+"/Storage") + `}`)
	case hlrRoot + "/Systems/S1/Storage", hlrRoot + "/Systems/S2/Storage":
		sys := strings.Split(r.hsPath(), "/")[4]
		return hsJSON(`{"Members":[` + link("/Systems/"+sys+"/Storage/C1") + `]}`)
	case hlrRoot + "/Systems/S1/Storage/C1", hlrRoot + "/Systems/S2/Storage/C1":
		sys := strings.Split(r.hsPath(), "/")[4]
		return hsJSON(`{"Id":"C1","Name":"controller of ` + sys + `","Drives":[` + link("/Systems/"+sys+"/Drives/D1") + `,` + link("/Systems/"+sys+"/Drives/D2") + `]}`)
	}
	return hsStatus(404)
}

// hlrDoc is a source with the steps of the four levels and one dataset that reads the step the caller names.
func hlrDoc(extraConn, dataset string) string {
	return `{"version":1,"id":"` + hsSource + `","adapter":"http","connection":{"base_url":"https://api.example.test` + hlrRoot + `","requests_per_second":1000` + extraConn + `,"auth":{"kind":"none"}},` +
		`"reads":[{"id":"rd_storage","steps":[` +
		`{"id":"systems","request":{"path":"/Systems"},"items":"Members"},` +
		`{"id":"system","from":{"values":{"href":"[\"@odata.id\"]"}},"request":{"follow":"{from.href}"}},` +
		`{"id":"storage","from":{"values":{"href":"Storage[\"@odata.id\"]"}},"request":{"follow":"{from.href}"},"items":"Members"},` +
		`{"id":"controller","from":{"values":{"href":"[\"@odata.id\"]","sys":"^.^.href"}},"request":{"follow":"{from.href}"}}]}],` +
		`"datasets":[` + dataset + `]}`
}

const hlrControllerDS = `{"id":"ds_controller","read":"rd_storage","step":"controller","natural_key":["sys","id"],"columns":[{"name":"sys","paths":["^.sys"],"transform":["last_segment"]},{"name":"id","paths":["Id"]},{"name":"name","paths":["Name"]}]}`

func hlrRows(pages []ingest.Page, cols ...string) []string {
	var out []string
	for _, p := range pages {
		for _, r := range p.Rows {
			var parts []string
			for _, c := range cols {
				parts = append(parts, r.Fields[c])
			}
			out = append(out, strings.Join(parts, "|"))
		}
	}
	return out
}

// [REQ-1452] [REQ-1454]
// A dataset reads the fourth step of a line of steps: the members of a collection, a resource of each, the collection it links to and a resource
// of each member of that, by following the links, and the values the earlier steps were asked with are read with ^ (the one before) and ^.^. (two before).
func TestHlrALineOfFourStepsIsFollowedByLinks(t *testing.T) {
	g := hsNew(t, hlrDoc(`,"follow_scope":"origin"`, hlrControllerDS), hlrServer)
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The values of the steps are links to the collection of storage, so ^.sys of the controller step is the one of the system before it.
	if got, want := hlrRows(pages, "id", "name"), []string{"C1|controller of S1", "C1|controller of S2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got, want := len(g.hsSrv.hsSeen), 1+2+2+2; got != want {
		t.Errorf("%d requests, want %d", got, want)
	}
	end := pages[len(pages)-1].End
	if !end.Complete {
		t.Errorf("the read of a source that gave everything is not complete: %+v", end)
	}
}

const (
	hlrSystemDS  = `{"id":"ds_system","read":"rd_storage","step":"system","natural_key":["id"],"columns":[{"name":"id","paths":["Id"]},{"name":"name","paths":["Name"]}]}`
	hlrStorageDS = `{"id":"ds_storage","read":"rd_storage","step":"storage","natural_key":["link"],"columns":[{"name":"link","paths":["[\"@odata.id\"]"],"transform":["last_segment"]}]}`
)

// [REQ-1457]
// Three datasets that read three steps of one read make the requests of the read once, not once for each dataset: as many requests as the
// dataset of the last step makes alone.
func TestHlrDatasetsOfOneReadDoNotMultiplyTheRequests(t *testing.T) {
	doc := hlrDoc(`,"follow_scope":"origin"`, hlrSystemDS+`,`+hlrStorageDS+`,`+hlrControllerDS)
	alone := hsNew(t, hlrDoc(`,"follow_scope":"origin"`, hlrControllerDS), hlrServer)
	if _, err := alone.hsRead(ingest.PageOptions{}); err != nil {
		t.Fatal(err)
	}
	g := hsNew(t, doc, hlrServer)
	want := [][]string{{"S1|system S1", "S2|system S2"}, {"Storage|", "Storage|"}, {"C1|controller of S1", "C1|controller of S2"}}
	cols := [][]string{{"id", "name"}, {"link"}, {"id", "name"}}
	for i, ds := range g.hsDef.Datasets {
		pages, err := g.hsReadDS(ds, ingest.PageOptions{})
		if err != nil {
			t.Fatalf("%s: %v", ds.ID, err)
		}
		if i != 1 {
			if got := hlrRows(pages, cols[i]...); !reflect.DeepEqual(got, want[i]) {
				t.Errorf("%s: %v, want %v", ds.ID, got, want[i])
			}
		}
		if end := pages[len(pages)-1].End; !end.Complete {
			t.Errorf("%s: not complete: %+v", ds.ID, end)
		}
	}
	if got, want := len(g.hsSrv.hsSeen), len(alone.hsSrv.hsSeen); got != want {
		t.Errorf("three datasets made %d requests, one made %d", got, want)
	}
}

// ownDoc is a source whose dataset has steps of its own: the systems, and the chassis each one links to by an array of links.
func hlrOwnDoc(extraConn, systemsRequest string) string {
	return `{"version":1,"id":"` + hsSource + `","adapter":"http","connection":{"base_url":"https://api.example.test` + hlrRoot + `","requests_per_second":1000` + extraConn + `,"auth":{"kind":"none"}},"datasets":[` +
		`{"id":"ds_chassis","steps":[{"id":"systems","request":` + systemsRequest + `,"items":"Members"},` +
		`{"id":"system","from":{"values":{"href":"[\"@odata.id\"]"}},"request":{"follow":"{from.href}","on_not_found":"skip"}},` +
		`{"id":"chassis","from":{"values":{"href":"Links.Chassis[*][\"@odata.id\"]"}},"request":{"follow":"{from.href}"}}],` +
		`"natural_key":["id"],"columns":[{"name":"id","paths":["Id"]}]}]}`
}

func hlrChassisServer(n int, r hsRequest) hsReply {
	switch r.hsPath() {
	case hlrRoot + "/Systems":
		return hsJSON(`{"Members":[{"@odata.id":"` + hlrRoot + `/Systems/A"},{"@odata.id":"https://other.example.test` + hlrRoot + `/Systems/B"},{"@odata.id":"/elsewhere/Systems/C"},{"@odata.id":"` + hlrRoot + `/Systems/D"}]}`)
	case hlrRoot + "/Systems/A":
		return hsJSON(`{"Links":{"Chassis":[{"@odata.id":"` + hlrRoot + `/Chassis/1"},{"@odata.id":"` + hlrRoot + `/Chassis/2"}]}}`)
	case hlrRoot + "/Systems/D":
		return hsStatus(404)
	case hlrRoot + "/Chassis/1", hlrRoot + "/Chassis/2":
		return hsJSON(`{"Id":"` + r.hsPath()[len(hlrRoot+"/Chassis/"):] + `"}`)
	}
	return hsStatus(404)
}

// [REQ-1444] [REQ-1454] [REQ-1455]
// A link to another server is never followed, and a link outside the path of base_url is followed only where follow_scope says origin; a value
// that is not followed is counted as not read, which makes the read what was seen, and one array of links gives a request for each of them.
func TestHlrALinkToAnotherServerIsNeverFollowedAndTheScopeIsTheBasePath(t *testing.T) {
	root := `{"path":"/Systems"}`
	for _, c := range []struct {
		name, conn string
		requests   int
	}{{"under the base path", ``, 1 + 1 + 1 + 2}, {"the whole origin", `,"follow_scope":"origin"`, 1 + 2 + 1 + 2}} {
		g := hsNew(t, hlrOwnDoc(c.conn, root), hlrChassisServer)
		pages, err := g.hsRead(ingest.PageOptions{})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := hlrRows(pages, "id"); !reflect.DeepEqual(got, []string{"1", "2"}) {
			t.Errorf("%s: %v", c.name, got)
		}
		for _, r := range g.hsSrv.hsSeen {
			if strings.Contains(r.hsURL, "other.example.test") {
				t.Errorf("%s: a request went to another server: %s", c.name, r.hsURL)
			}
		}
		if len(g.hsSrv.hsSeen) != c.requests {
			t.Errorf("%s: %d requests, want %d", c.name, len(g.hsSrv.hsSeen), c.requests)
		}
		end := pages[len(pages)-1].End
		if end.Complete || !end.SeenOnly || !strings.Contains(end.Reason, "not read") {
			t.Errorf("%s: a read that passed over values is what was seen: %+v", c.name, end)
		}
	}
}

// [REQ-1455]
// A step that gives more values than a step may hold ends the read with an error that names source.step_values_limit and holds no value.
func TestHlrAStepThatHoldsTooManyValuesEndsTheReadWithAnError(t *testing.T) {
	g := hsNew(t, hlrOwnDoc(`,"follow_scope":"origin"`, `{"path":"/Systems"}`), hlrChassisServer)
	g.hsReader.ceil.ParentBytes = 200
	_, err := g.hsRead(ingest.PageOptions{})
	se, ok := ingest.SourceErrorOf(err)
	if !ok || !strings.Contains(se.Message, "source.step_values_limit") || strings.Contains(se.Message, "/Systems/A") {
		t.Errorf("%v", err)
	}
}

// [REQ-1456]
// A check of a dataset on the fourth step reads the first value of each step before it, and sends no more than a request for each step.
func TestHlrACheckOfAStepReadsOneValueOfEachStepBefore(t *testing.T) {
	g := hsNew(t, hlrDoc(`,"follow_scope":"origin"`, hlrControllerDS), hlrServer)
	res := g.hsReader.Check(hsCtx, hsSource, g.hsDef.Datasets[0])
	if res.Kind != ingest.CheckOK {
		t.Fatalf("%+v", res)
	}
	if n := len(g.hsSrv.hsSeen); n < 4 || n > 6 {
		t.Errorf("%d requests for a line of four steps", n)
	}
	prev, err := g.hsReader.Preview(hsCtx, hsSource, g.hsDef.Datasets[0], ingest.PreviewOptions{})
	if err != nil || len(prev.Pages) == 0 || prev.Note == "" {
		t.Errorf("%v %+v", err, prev.Note)
	}
}
