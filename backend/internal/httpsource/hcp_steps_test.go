package httpsource

import (
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The tests of the steps of a read that the first definitions of an HTTP source did not reach (ADR-0251): a POST in a step, in a form or in JSON,
// the values taken from the step before that are passed through a transform on their way into the next request, and a line of five steps of links.
// Every helper here begins with hcp. The names, the addresses and the values are made up.

// hcpDoc is a source whose base address is /v1 and whose datasets and reads are given.
func hcpDoc(conn, reads string, datasets ...string) string {
	if reads != "" {
		reads = `"reads":[` + reads + `],`
	}
	return `{"version":1,"id":"` + hsSource + `","adapter":"http","connection":{"base_url":"https://api.example.test/v1","requests_per_second":1000` + conn + `,"auth":{"kind":"none"}},` +
		reads + `"datasets":[` + strings.Join(datasets, ",") + `]}`
}

const hcpVMColumns = `"natural_key":["id"],"columns":[{"name":"id"},{"name":"name"}]`

// hcpPostServer is a source that lists the ids by a POST of a form and gives the detail of one id by a POST in JSON or in a form.
func hcpPostServer(n int, r hsRequest) hsReply {
	switch r.hsPath() {
	case "/v1/export":
		return hsJSON(`{"items":[{"id":"a"},{"id":"b"}]}`)
	case "/v1/vm/detail":
		id := ""
		if form, err := url.ParseQuery(r.hsBody); err == nil && form.Get("id") != "" {
			id = form.Get("id")
		} else if i := strings.Index(r.hsBody, `"id":"`); i >= 0 {
			id = strings.SplitN(r.hsBody[i+len(`"id":"`):], `"`, 2)[0]
		}
		if id == "" {
			return hsStatus(400)
		}
		return hsJSON(`{"items":[{"id":"` + id + `","name":"vm ` + id + `"}]}`)
	}
	return hsStatus(404)
}

func hcpRows(pages []ingest.Page, cols ...string) []string { return hlrRows(pages, cols...) }

// [REQ-1820]
// A POST among the steps of a dataset reads, as the POST of a dataset does, once the dataset says post_reads: the first step sends a form,
// the next one sends the value it took from the step before in a JSON body, and the form and the body reach the source as they are written.
func TestHcpAPostInAStepOfADatasetSendsItsFormAndItsBody(t *testing.T) {
	ds := `{"id":"ds_vm","post_reads":true,"steps":[` +
		`{"id":"ids","request":{"method":"POST","format":"form","path":"/export","body":{"kind":"vm","tag":["x","y"]}},"items":"items"},` +
		`{"id":"vm","from":{"values":{"id":"id"}},"request":{"method":"POST","path":"/vm/detail","body":{"id":"{from.id}","full":true}},"items":"items"}],` + hcpVMColumns + `}`
	g := hsNew(t, hcpDoc("", "", ds), hcpPostServer)
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hcpRows(pages, "id", "name"), []string{"a|vm a", "b|vm b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	seen := g.hsSrv.hsSeen
	if len(seen) != 3 || seen[0].hsMethod != "POST" || seen[0].hsFirst("Content-Type") != "application/x-www-form-urlencoded" {
		t.Fatalf("the requests: %d", len(seen))
	}
	if form, _ := url.ParseQuery(seen[0].hsBody); !reflect.DeepEqual(form, url.Values{"kind": {"vm"}, "tag": {"x", "y"}}) {
		t.Errorf("the form of the first step: %v", form)
	}
	if seen[1].hsMethod != "POST" || !strings.HasPrefix(seen[1].hsFirst("Content-Type"), "application/json") || !strings.Contains(seen[1].hsBody, `"id":"a"`) || !strings.Contains(seen[1].hsBody, `"full":true`) {
		t.Errorf("the body of the second step: %s %q", seen[1].hsFirst("Content-Type"), seen[1].hsBody)
	}
	if end := pages[len(pages)-1].End; !end.Complete {
		t.Errorf("the read is not complete: %+v", end)
	}
}

// [REQ-1820]
// A read of the source that says post_reads gives it to the datasets that read it, in each step: the first step asks by JSON, and the
// step of a dataset asks with a form that has the value of the step before.
func TestHcpAPostInAStepOfAReadOfTheSourceSendsAFormWithTheValueOfTheStepBefore(t *testing.T) {
	read := `{"id":"rd_vm","post_reads":true,"steps":[` +
		`{"id":"ids","request":{"method":"POST","path":"/export","body":{"kind":"vm"}},"items":"items"},` +
		`{"id":"vm","from":{"values":{"id":"id"}},"request":{"method":"POST","format":"form","path":"/vm/detail","body":{"id":"{from.id}"}},"items":"items"}]}`
	ds := `{"id":"ds_vm","read":"rd_vm","step":"vm",` + hcpVMColumns + `}`
	g := hsNew(t, hcpDoc("", read, ds), hcpPostServer)
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hcpRows(pages, "id", "name"), []string{"a|vm a", "b|vm b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if last := g.hsSrv.hsSeen[2]; last.hsFirst("Content-Type") != "application/x-www-form-urlencoded" || last.hsBody != "id=b" {
		t.Errorf("the form of the last request: %q %q", last.hsFirst("Content-Type"), last.hsBody)
	}
}

// [REQ-1820]
// A POST in a step needs post_reads, as a POST of a dataset does: without it the definition is not valid, and the error is at the step.
func TestHcpAPostInAStepWithoutPostReadsIsRefused(t *testing.T) {
	ds := `{"id":"ds_vm","steps":[{"id":"ids","request":{"method":"POST","path":"/export"},"items":"items"}],` + hcpVMColumns + `}`
	_, err := ingest.ParseAdapterSource(strings.NewReader(hcpDoc("", "", ds)))
	if err == nil || !strings.Contains(err.Error(), "post_reads") {
		t.Errorf("a POST in a step with no post_reads: %v", err)
	}
	read := `{"id":"rd_vm","steps":[{"id":"ids","request":{"method":"POST","path":"/export"},"items":"items"}]}`
	_, err = ingest.ParseAdapterSource(strings.NewReader(hcpDoc("", read, `{"id":"ds_vm","read":"rd_vm","step":"ids",`+hcpVMColumns+`}`)))
	if err == nil || !strings.Contains(err.Error(), "post_reads") {
		t.Errorf("a POST in a read with no post_reads: %v", err)
	}
}

// hcpLinkServer lists two systems by links and answers the detail of one by its id, in the path, in the query or in a body.
func hcpLinkServer(n int, r hsRequest) hsReply {
	link := func(id string) string { return `{"link":"/v1/Systems/` + id + `/"}` }
	switch r.hsPath() {
	case "/v1/Systems":
		return hsJSON(`{"Members":[` + link("S1") + `,` + link("S2") + `]}`)
	case "/v1/detail/S1", "/v1/detail/S2":
		return hsJSON(`{"items":[{"id":"` + strings.TrimPrefix(r.hsPath(), "/v1/detail/") + `","name":"by path"}]}`)
	case "/v1/detail":
		id := r.hsQuery().Get("sys")
		if id == "" {
			if i := strings.Index(r.hsBody, `"sys":"`); i >= 0 {
				id = strings.SplitN(r.hsBody[i+len(`"sys":"`):], `"`, 2)[0]
			}
		}
		if id == "" {
			if form, err := url.ParseQuery(r.hsBody); err == nil {
				id = form.Get("sys")
			}
		}
		return hsJSON(`{"items":[{"id":"` + id + `","name":"by ` + r.hsMethod + `"}]}`)
	}
	return hsStatus(404)
}

const hcpTake = `"from":{"values":{"id":"link"},"transform":{"id":["last_segment"]}}`

func hcpTakeDS(request, post string) string {
	return `{"id":"ds_vm",` + post + `"steps":[{"id":"systems","request":{"path":"/Systems"},"items":"Members"},` +
		`{"id":"vm",` + hcpTake + `,"request":` + request + `,"items":"items"}],` + hcpVMColumns + `}`
}

// [REQ-1821]
// The id that a link ends with is taken out of the value of the step before by from.transform and goes into the path, into the query, into a JSON
// body and into a form of the next request, one request for each link; the link itself is never sent in them.
func TestHcpTheIdOfALinkGoesIntoThePathTheQueryAndTheBodyOfTheNextRequest(t *testing.T) {
	for _, c := range []struct {
		name, request, post string
		check               func(t *testing.T, r hsRequest)
	}{
		{"the path", `{"path":"/detail/{from.id}"}`, ``, func(t *testing.T, r hsRequest) {
			if !strings.HasPrefix(r.hsPath(), "/v1/detail/S") || r.hsURL != "https://api.example.test"+r.hsPath() {
				t.Errorf("%s", r.hsURL)
			}
		}},
		{"the query", `{"path":"/detail","query":{"sys":"{from.id}"}}`, ``, func(t *testing.T, r hsRequest) {
			if got := r.hsQuery().Get("sys"); got != "S1" && got != "S2" {
				t.Errorf("%s", r.hsURL)
			}
		}},
		{"a JSON body", `{"method":"POST","path":"/detail","body":{"sys":"{from.id}"}}`, `"post_reads":true,`, func(t *testing.T, r hsRequest) {
			if !strings.Contains(r.hsBody, `"sys":"S`) || strings.Contains(r.hsBody, "Systems") {
				t.Errorf("%s", r.hsBody)
			}
		}},
		{"a form", `{"method":"POST","format":"form","path":"/detail","body":{"sys":"{from.id}"}}`, `"post_reads":true,`, func(t *testing.T, r hsRequest) {
			if form, _ := url.ParseQuery(r.hsBody); form.Get("sys") != "S1" && form.Get("sys") != "S2" {
				t.Errorf("%s", r.hsBody)
			}
		}},
	} {
		g := hsNew(t, hcpDoc("", "", hcpTakeDS(c.request, c.post)), hcpLinkServer)
		pages, err := g.hsRead(ingest.PageOptions{})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := hcpRows(pages, "id"); !reflect.DeepEqual(got, []string{"S1", "S2"}) {
			t.Errorf("%s: %v", c.name, got)
		}
		if len(g.hsSrv.hsSeen) != 3 {
			t.Fatalf("%s: %d requests", c.name, len(g.hsSrv.hsSeen))
		}
		for _, r := range g.hsSrv.hsSeen[1:] {
			c.check(t, r)
		}
		if end := pages[len(pages)-1].End; !end.Complete {
			t.Errorf("%s: not complete: %+v", c.name, end)
		}
	}
}

// [REQ-1821] [REQ-1826] [REQ-1829]
// A value that has no transform and has a slash is not sent, as before, and the read says why in words that name the way out and never
// hold the value; with the transform every value is read and the read is complete.
func TestHcpALinkWithASlashIsNotSentAndTheReasonSaysWhatToDo(t *testing.T) {
	ds := strings.Replace(hcpTakeDS(`{"path":"/detail/{from.id}"}`, ``), `,"transform":{"id":["last_segment"]}`, ``, 1)
	g := hsNew(t, hcpDoc("", "", ds), hcpLinkServer)
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.hsSrv.hsSeen) != 1 || len(hcpRows(pages, "id")) != 0 {
		t.Errorf("%d requests, rows %v: a link with slashes is sent in a path", len(g.hsSrv.hsSeen), hcpRows(pages, "id"))
	}
	last := pages[len(pages)-1].End
	if last.Complete || (!strings.Contains(last.Reason, "last_segment") && !strings.Contains(last.Reason, "slash")) || strings.Contains(last.Reason, "Systems/S1") {
		t.Errorf("the reason: %+v", last)
	}
	// the number and the words of what was not sent go to the run as a warning of the dataset: two links, the fixed words, no value
	if len(last.NotSent) != 1 || last.NotSent[0].Count != 2 || !strings.Contains(last.NotSent[0].Reason, "last_segment") || strings.Contains(last.NotSent[0].Reason, "Systems") {
		t.Errorf("what was not sent: %+v", last.NotSent)
	}
}

// [REQ-1821] [REQ-1829]
// A value that still has an encoded slash, dot or backslash after its transform is not sent either, and the reason says how to mend it (decode it,
// or take the part that is needed) without the value in it.
func TestHcpAnEncodedSeparatorLeftAfterTheTransformIsNotSentAndTheReasonSaysWhatToDo(t *testing.T) {
	ds := strings.Replace(hcpTakeDS(`{"path":"/detail/{from.id}"}`, ``), `["last_segment"]`, `["last_segment",{"op":"suffix","text":"%2Fsecret-tail"}]`, 1)
	g := hsNew(t, hcpDoc("", "", ds), hcpLinkServer)
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.hsSrv.hsSeen) != 1 || len(hcpRows(pages, "id")) != 0 {
		t.Errorf("%d requests, rows %v: a value with an encoded slash is sent", len(g.hsSrv.hsSeen), hcpRows(pages, "id"))
	}
	last := pages[len(pages)-1].End
	if last.Complete || !strings.Contains(last.Reason, "encoded") || !strings.Contains(last.Reason, "last_segment") || !strings.Contains(last.Reason, "last segment of a link") || !strings.Contains(last.Reason, "transform match") || !strings.Contains(last.Reason, "not encoded") || strings.Contains(last.Reason, "decode") ||
		strings.Contains(last.Reason, "secret-tail") || strings.Contains(last.Reason, "S1") {
		t.Errorf("the reason: %+v", last)
	}
	if len(last.NotSent) != 1 || last.NotSent[0].Count != 2 || !strings.Contains(last.NotSent[0].Reason, "encoded") || strings.Contains(last.NotSent[0].Reason, "secret-tail") {
		t.Errorf("what was not sent: %+v", last.NotSent)
	}
}

// [REQ-1821]
// A value that the transform gives no value for is not sent and counts as not read: a pattern that does not match makes every value of the step
// before one that is passed over, and the read is not complete.
func TestHcpAValueTheTransformGivesNothingForIsPassedOver(t *testing.T) {
	ds := strings.Replace(hcpTakeDS(`{"path":"/detail/{from.id}"}`, ``), `["last_segment"]`, `[{"op":"match","pattern":"^nothing-([0-9]+)$"}]`, 1)
	g := hsNew(t, hcpDoc("", "", ds), hcpLinkServer)
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if end := pages[len(pages)-1].End; len(g.hsSrv.hsSeen) != 1 || end.Complete {
		t.Errorf("%d requests, %+v", len(g.hsSrv.hsSeen), end)
	}
}

// [REQ-1821]
// A transform for a name that from.values does not have, a list with no operation, an operation that is not one and a transform of the first step
// (which takes nothing) are refused where the definition is read, with the place of the step and of the name; a parent block gets the same checks.
func TestHcpATransformOfTheValuesThatCannotBeUsedIsRefusedWhereItIs(t *testing.T) {
	for name, c := range map[string]struct{ from, to, want string }{
		"a name that values does not have": {`"transform":{"id":["last_segment"]}`, `"transform":{"other":["last_segment"]}`, "values does not have"},
		"a list with no operation":         {`"transform":{"id":["last_segment"]}`, `"transform":{"id":[]}`, "no operation"},
		"an operation that is none":        {`"transform":{"id":["last_segment"]}`, `"transform":{"id":["reverse"]}`, "reverse"},
		"four operations":                  {`"transform":{"id":["last_segment"]}`, `"transform":{"id":["trim","lower","upper","trim"]}`, "at most"},
	} {
		doc := hcpDoc("", "", strings.Replace(hcpTakeDS(`{"path":"/detail/{from.id}"}`, ``), c.from, c.to, 1))
		_, err := ingest.ParseAdapterSource(strings.NewReader(doc))
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "from.transform") {
			t.Errorf("%s: %v", name, err)
		}
	}
	parent := `{"id":"ds_ids","collect":false,"request":{"path":"/Systems"},"records_path":"Members"},` +
		`{"id":"ds_vm","parent":{"dataset":"ds_ids","values":{"id":"link"},"transform":{"id":["last_segment"]}},"request":{"path":"/detail/{parent.id}"},"records_path":"items",` + hcpVMColumns + `}`
	if _, err := ingest.ParseAdapterSource(strings.NewReader(hcpDoc("", "", parent))); err != nil {
		t.Errorf("the transform of a parent block: %v", err)
	}
	bad := strings.Replace(parent, `"transform":{"id":["last_segment"]}`, `"transform":{"nope":["last_segment"]}`, 1)
	if _, err := ingest.ParseAdapterSource(strings.NewReader(hcpDoc("", "", bad))); err == nil || !strings.Contains(err.Error(), "parent.transform") {
		t.Errorf("a transform of a parent block for a name it has not: %v", err)
	}
	first := strings.Replace(hcpTakeDS(`{"path":"/detail/{from.id}"}`, ``), `{"id":"systems","request"`, `{"id":"systems","from":{"values":{"x":"y"}},"request"`, 1)
	if _, err := ingest.ParseAdapterSource(strings.NewReader(hcpDoc("", "", first))); err == nil {
		t.Error("a first step with from was accepted")
	}
}

// [REQ-1821]
// A child dataset (parent block) reads with the transform of its values too: the id of the link goes into the path of the child.
func TestHcpAChildDatasetTakesTheIdOfALinkWithTheTransformOfItsParentBlock(t *testing.T) {
	parent := `{"id":"ds_ids","collect":false,"request":{"path":"/Systems"},"records_path":"Members"},` +
		`{"id":"ds_vm","parent":{"dataset":"ds_ids","values":{"id":"link"},"transform":{"id":["last_segment"]}},"request":{"path":"/detail/{parent.id}"},"records_path":"items",` + hcpVMColumns + `}`
	g := hsNew(t, hcpDoc("", "", parent), hcpLinkServer)
	pages, err := g.hsReadDS(g.hsDef.Datasets[1], ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := hcpRows(pages, "id"); !reflect.DeepEqual(got, []string{"S1", "S2"}) {
		t.Errorf("%v", got)
	}
}

// hcpDepthServer answers a source of five levels of links: the systems, a system, the storage of a system, a controller of the storage, and a drive
// of the controller, which is asked for by a POST of its id.
func hcpDepthServer(n int, r hsRequest) hsReply {
	link := func(p string) string { return `{"@odata.id":"` + hlrRoot + p + `"}` }
	switch r.hsPath() {
	case hlrRoot + "/Systems":
		return hsJSON(`{"Members":[` + link("/Systems/S1") + `,` + link("/Systems/S2") + `]}`)
	case hlrRoot + "/Systems/S1", hlrRoot + "/Systems/S2":
		id := strings.TrimPrefix(r.hsPath(), hlrRoot+"/Systems/")
		return hsJSON(`{"Id":"` + id + `","Storage":` + link("/Systems/"+id+"/Storage") + `}`)
	case hlrRoot + "/Systems/S1/Storage", hlrRoot + "/Systems/S2/Storage":
		sys := strings.Split(r.hsPath(), "/")[4]
		return hsJSON(`{"Members":[` + link("/Systems/"+sys+"/Storage/C1") + `]}`)
	case hlrRoot + "/Systems/S1/Storage/C1", hlrRoot + "/Systems/S2/Storage/C1":
		sys := strings.Split(r.hsPath(), "/")[4]
		return hsJSON(`{"Drives":[` + link("/Systems/"+sys+"/Drives/"+sys+"-D1") + `,` + link("/Systems/"+sys+"/Drives/"+sys+"-D2") + `]}`)
	case hlrRoot + "/Drives:query":
		if r.hsMethod != "POST" {
			return hsStatus(405)
		}
		var id string
		if i := strings.Index(r.hsBody, `"drive":"`); i >= 0 {
			id = strings.SplitN(r.hsBody[i+len(`"drive":"`):], `"`, 2)[0]
		}
		return hsJSON(`{"items":[{"Id":"` + id + `","Name":"drive ` + id + `"}]}`)
	}
	return hsStatus(404)
}

// hcpDepthDoc is a source of five steps of links, the last of which is a POST that takes the id a link ends with.
func hcpDepthDoc() string {
	read := `{"id":"rd_drive","post_reads":true,"steps":[` +
		`{"id":"systems","request":{"path":"/Systems"},"items":"Members"},` +
		`{"id":"system","from":{"values":{"href":"[\"@odata.id\"]"}},"request":{"follow":"{from.href}"}},` +
		`{"id":"storage","from":{"values":{"href":"Storage[\"@odata.id\"]"}},"request":{"follow":"{from.href}"},"items":"Members"},` +
		`{"id":"controller","from":{"values":{"href":"[\"@odata.id\"]"}},"request":{"follow":"{from.href}"}},` +
		`{"id":"drive","from":{"values":{"drive":"Drives[*][\"@odata.id\"]"},"transform":{"drive":["last_segment"]}},"request":{"method":"POST","path":"/Drives:query","body":{"drive":"{from.drive}"}},"items":"items"}]}`
	ds := `{"id":"ds_drive","read":"rd_drive","step":"drive","natural_key":["id"],"columns":[{"name":"id","paths":["Id"]},{"name":"name","paths":["Name"]},{"name":"asked","paths":["^.drive"]}]}`
	return `{"version":1,"id":"` + hsSource + `","adapter":"http","connection":{"base_url":"https://api.example.test` + hlrRoot + `","requests_per_second":1000,"follow_scope":"origin","auth":{"kind":"none"}},` +
		`"reads":[` + read + `],"datasets":[` + ds + `]}`
}

// [REQ-1823]
// A read of five steps, the most there are, goes down five levels of links to the drives and asks for each drive by a POST of the id its link ends
// with: every drive of every system is read once, with the value the last step was asked with, and the read is complete.
func TestHcpAReadOfFiveStepsOfLinksEndsWithAPostOfTheIdAtTheEndOfALink(t *testing.T) {
	g := hsNew(t, hcpDepthDoc(), hcpDepthServer)
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"S1-D1|drive S1-D1|S1-D1", "S1-D2|drive S1-D2|S1-D2", "S2-D1|drive S2-D1|S2-D1", "S2-D2|drive S2-D2|S2-D2"}
	if got := hcpRows(pages, "id", "name", "asked"); !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got, want := len(g.hsSrv.hsSeen), 1+2+2+2+4; got != want {
		t.Errorf("%d requests, want %d", got, want)
	}
	if end := pages[len(pages)-1].End; !end.Complete {
		t.Errorf("the read of a source that gave everything is not complete: %+v", end)
	}
	for _, r := range g.hsSrv.hsSeen {
		if r.hsMethod == "POST" && strings.Contains(r.hsBody, "Systems") {
			t.Errorf("a link went in a body: %s", r.hsBody)
		}
	}
}
