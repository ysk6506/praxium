package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// The definitions and rules of the practical fixes of the HTTP source (ADR-0171): where the pagination puts its parameters, a column
// with a constant value, [?name=value] in the path of a column, and the limit of the bytes a run stages.

// hpfDoc is the definition of an HTTP source with the datasets given.
func hpfDoc(datasets ...string) string {
	return `{"version":1,"id":"src_x","adapter":"http","connection":{"base_url":"https://api.example.test/v1","auth":{"kind":"none"}},"datasets":[` + strings.Join(datasets, ",") + `]}`
}

func hpfRPC(pagination string) string {
	return `{"id":"ds_a","post_reads":true,"request":{"method":"POST","path":"/rpc","body":{"jsonrpc":"2.0","method":"list","params":{"status":"active"}}},` +
		`"records_path":"result.items","pagination":` + pagination + `,"natural_key":["id"],"columns":[{"name":"id"}]}`
}

// hpfCodes is the (code, pointer) of every error the definition has.
func hpfCodes(t *testing.T, doc string) []string {
	t.Helper()
	_, err := ParseAdapterSource(strings.NewReader(doc))
	if err == nil {
		return nil
	}
	de, ok := DefinitionErrorsOf(err)
	if !ok {
		t.Fatalf("not a definition error: %v", err)
	}
	var out []string
	for _, e := range de.List {
		out = append(out, e.Code+" "+e.Pointer)
	}
	return out
}

// [REQ-1171]
func TestHpfThePageParametersGoInTheBodyOfAPostAsPathsAndAGetOrACollisionIsADefinitionError(t *testing.T) {
	good := `{"kind":"page","params_in":"body","page_param":"params.page","size_param":"params.size","size":50,"first_page":1}`
	if got := hpfCodes(t, hpfDoc(hpfRPC(good))); got != nil {
		t.Fatalf("a pagination in the body of a POST: %v", got)
	}
	// the older way, a cursor with one key in the body, and a query that has the same names as before, still read
	old := `{"kind":"cursor","cursor_param":"cursor","cursor_in":"body","next_cursor_path":"result.next"}`
	if got := hpfCodes(t, hpfDoc(hpfRPC(old))); got != nil {
		t.Fatalf("cursor_in body: %v", got)
	}
	cases := map[string]struct{ doc, want string }{
		"a GET": {strings.Replace(hpfDoc(`{"id":"ds_a","request":{"path":"/a"},"pagination":`+good+`,"natural_key":["id"],"columns":[{"name":"id"}]}`), `"post_reads"`, `"x"`, 1),
			"source.request.body_needs_post /datasets/0/pagination/params_in"},
		"a place the body has": {hpfDoc(hpfRPC(`{"kind":"page","params_in":"body","page_param":"params.status","size_param":"params.size","size":5,"first_page":1}`)),
			"source.pagination.param_invalid /datasets/0/pagination/page_param"},
		"through a value that is no object": {hpfDoc(hpfRPC(`{"kind":"page","params_in":"body","page_param":"method.page","size_param":"params.size","size":5,"first_page":1}`)),
			"source.pagination.param_invalid /datasets/0/pagination/page_param"},
		"one inside the other": {hpfDoc(hpfRPC(`{"kind":"page","params_in":"body","page_param":"params.page","size_param":"params.page.size","size":5,"first_page":1}`)),
			"source.pagination.param_invalid /datasets/0/pagination/size_param"},
		"not a place": {hpfDoc(hpfRPC(`{"kind":"page","params_in":"body","page_param":"params..page","size_param":"params.size","size":5,"first_page":1}`)),
			"source.pagination.param_invalid /datasets/0/pagination/page_param"},
		"not query or body": {hpfDoc(hpfRPC(`{"kind":"page","params_in":"header","page_param":"page","size_param":"size","size":5,"first_page":1}`)),
			"source.pagination.param_invalid /datasets/0/pagination/params_in"},
		"two places": {hpfDoc(hpfRPC(`{"kind":"cursor","params_in":"body","cursor_in":"query","cursor_param":"c","next_cursor_path":"n"}`)),
			"source.pagination.param_invalid /datasets/0/pagination/params_in"},
		"a kind that has no parameters": {hpfDoc(hpfRPC(`{"kind":"next_url","params_in":"body","next_path":"n"}`)),
			"source.pagination.field_not_for_kind /datasets/0/pagination/params_in"},
	}
	for name, c := range cases {
		if got := hpfCodes(t, c.doc); !slices.Contains(got, c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, got)
		}
	}
}

// [REQ-1172]
func TestHpfAColumnHasAConstantValueForHttpAndPostgresAndNotForFilesOrWithPaths(t *testing.T) {
	ds := func(col string) string {
		return `{"id":"ds_a","request":{"path":"/a"},"records_path":"items","natural_key":["id"],"columns":[{"name":"id"},` + col + `]}`
	}
	if got := hpfCodes(t, hpfDoc(ds(`{"name":"vendor","value":"acme"}`))); got != nil {
		t.Fatalf("a constant column: %v", got)
	}
	if got := hpfCodes(t, hpfDoc(ds(`{"name":"vendor","value":"acme","paths":["v"]}`))); !slices.Contains(got, "source.column.name_invalid /datasets/0/columns/1/value") {
		t.Errorf("a value and paths: %v", got)
	}
	file := `{"id":"src_f","adapter":"file","datasets":[{"id":"ds_a","parser":"csv","natural_key":["id"],"columns":[{"name":"id"},{"name":"vendor","value":"acme"}]}]}`
	if got := hpfCodes(t, file); !slices.Contains(got, "source.dataset.field_not_for_adapter /datasets/0/columns/1/value") {
		t.Errorf("a file: %v", got)
	}
	// the row of a record has the constant, also where the record has a key of that name, and for a column with no path at all
	src, err := ParseAdapterSource(strings.NewReader(hpfDoc(ds(`{"name":"vendor","value":"acme"}`))))
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewRowBuilder(src.Datasets[0])
	if err != nil {
		t.Fatal(err)
	}
	tbl := b.Record(map[string]any{"id": "s1", "vendor": "other"}, 1, "")
	if len(tbl.Rows) != 1 || tbl.Rows[0].Fields["vendor"] != "acme" || tbl.Rows[0].Fields["id"] != "s1" {
		t.Fatalf("%+v", tbl)
	}
}

func hpfDecode(t *testing.T, text string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// [REQ-1176]
func TestHpfAPathPicksTheOneElementOfAnArrayThatHasTheKeyAndNoneIsNoValueAndManyIsAmbiguous(t *testing.T) {
	doc := hpfDecode(t, `{"property":[{"name":"summary|guest|ipAddress","value":"10.0.0.1"},{"name":"summary.guest.hostName","value":"h1"},{"name":"dup","value":"a"},{"name":"dup","value":"b"},{"name":7,"value":"seven"},{"name":"empty","value":""}]}`)
	pick := func(text string) (string, bool, bool) {
		p, err := ParsePath(text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		return p.PickChecked(doc)
	}
	for text, want := range map[string]string{
		"property[?name=summary|guest|ipAddress].value":  "10.0.0.1",
		`property[?name="summary.guest.hostName"].value`: "h1",
		"property[?name=7].value":                        "seven",
	} {
		if got, ok, many := pick(text); got != want || !ok || many {
			t.Errorf("%s: %q %v %v", text, got, ok, many)
		}
	}
	if got, ok, many := pick("property[?name=absent].value"); got != "" || ok || many {
		t.Errorf("none: %q %v %v", got, ok, many)
	}
	if got, ok, many := pick("property[?name=dup].value"); got != "" || ok || !many {
		t.Errorf("two: %q %v %v", got, ok, many)
	}
	if got, ok, many := pick("property[?name=empty].value"); got != "" || ok || many {
		t.Errorf("an element that is found and has no value: %q %v %v", got, ok, many)
	}
	// a key that is no array, and a path that goes on after the element, give nothing
	if _, ok, _ := pick("property.0[?name=x].value"); ok {
		t.Error("a filter of an object")
	}
	// Lookup and Pick give no value for two elements, as before there was a filter they gave none for what is not there
	p, _ := ParsePath("property[?name=dup]")
	if _, ok := p.Lookup(doc); ok {
		t.Error("Lookup of two elements")
	}
	// records_path and the places of the answer that are read as it comes do not read the notation
	if _, err := ParseRecordsPath("result[?name=x].items"); err == nil || !strings.Contains(err.Error(), "records_path") {
		t.Errorf("records_path: %v", err)
	}
	total := hpfRPC(`{"kind":"page","page_param":"page","size_param":"size","size":5,"first_page":1,"total_path":"result[?name=n].v"}`)
	if got := hpfCodes(t, hpfDoc(total)); !slices.Contains(got, "source.path.unsupported /datasets/0/pagination/total_path") {
		t.Errorf("total_path: %v", got)
	}
}

// [REQ-1176]
func TestHpfARecordWhoseColumnPathFindsTwoElementsIsAnUnreadableLineAndOneThatFindsNoneHasNoValue(t *testing.T) {
	ds := `{"id":"ds_a","request":{"path":"/a"},"records_path":"items","natural_key":["id"],"columns":[{"name":"id"},{"name":"ip","paths":["property[?name=ip].value"]}]}`
	src, err := ParseAdapterSource(strings.NewReader(hpfDoc(ds)))
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewRowBuilder(src.Datasets[0])
	if err != nil {
		t.Fatal(err)
	}
	one := b.Record(hpfDecode(t, `{"id":"s1","property":[{"name":"ip","value":"10.0.0.1"}]}`), 1, "page 1, record 1")
	none := b.Record(hpfDecode(t, `{"id":"s2","property":[{"name":"other","value":"x"}]}`), 2, "page 1, record 2")
	two := b.Record(hpfDecode(t, `{"id":"s3","property":[{"name":"ip","value":"a"},{"name":"ip","value":"b"}]}`), 3, "page 1, record 3")
	if len(one.Rows) != 1 || one.Rows[0].Fields["ip"] != "10.0.0.1" {
		t.Errorf("one: %+v", one)
	}
	if len(none.Rows) != 1 || none.Rows[0].Fields["id"] != "s2" {
		t.Errorf("none: %+v", none)
	} else if _, has := none.Rows[0].Fields["ip"]; has {
		t.Errorf("none has a value: %+v", none.Rows[0].Fields)
	}
	if len(two.Rows) != 0 || len(two.Unreadable) != 1 || !strings.HasPrefix(two.Unreadable[0].Reason, ReasonAmbiguousPath) {
		t.Errorf("two: %+v", two)
	}
	// the same in a line of JSON lines of a file
	jl := Dataset{ID: "ds_a", Parser: ParserJSONLines, NaturalKey: []string{"id"}, Columns: []Column{{Name: "id", Paths: []string{"id"}}, {Name: "ip", Paths: []string{"property[?name=ip].value"}}}}
	got := Parse(jl, []byte(`{"id":"s1","property":[{"name":"ip","value":"a"},{"name":"ip","value":"b"}]}`+"\n"+`{"id":"s2","property":[{"name":"ip","value":"c"}]}`+"\n"))
	if len(got.Rows) != 1 || got.Rows[0].Fields["ip"] != "c" || len(got.Unreadable) != 1 {
		t.Errorf("json lines: %+v", got)
	}
}

// hpfStageSource is a file source with the limit of the bytes a run stages.
func hpfStageSource(limit string) string {
	return strings.Replace(sourceJSON, `"adapter":"file",`, `"adapter":"file","limits":{`+limit+`},`, 1)
}

// [REQ-1173]
func TestHpfARunStopsBeforeThePageThatTakesItOverTheLimitOfTheBytesItStages(t *testing.T) {
	if _, err := ParseSource(strings.NewReader(hpfStageSource(`"max_stage_bytes":-1`))); err == nil {
		t.Error("a limit below 0 was accepted")
	}
	if (&Limits{}).WithDefaults().MaxStageBytes != DefaultMaxStageBytes || stageLimitOf(nil) != DefaultMaxStageBytes {
		t.Error("the default of the limit")
	}
	const limit = 100_000
	src, _, stop := sxEndless("asset_id,rack_name,total_u\n", sxRackRow, 100_000)
	defer stop()
	w := &sxWatched{src: src}
	mem := &sxMemory{}
	_, err := Intake{Reader: w, Sink: mem, Plan: sxScalePlan(t, hpfStageSource(`"max_stage_bytes":100000`), mappingJSON), Options: PageOptions{MaxRows: 100}}.Run(context.Background())
	var over *StageLimitError
	if !errors.As(err, &over) || over.Limit != limit || over.Bytes <= limit {
		t.Fatalf("the run ended with %v", err)
	}
	var staged int64
	for _, p := range mem.pages {
		staged += p.Bytes()
	}
	if len(mem.pages) == 0 || staged > limit {
		t.Errorf("%d pages with %d bytes were staged", len(mem.pages), staged)
	}
	if over.Bytes < staged || !w.closed.Load() {
		t.Errorf("the run would have staged %d bytes after %d; closed %v", over.Bytes, staged, w.closed.Load())
	}
	if r := over.Reason(); r.Code != GuardStageLimit || !r.Stop || r.Bytes != over.Bytes || r.Limit != limit || slices.Contains(GuardCodes(), GuardStageLimit) {
		t.Errorf("the reason: %+v", r)
	}
	// with room enough the same source is received whole
	src2, _, stop2 := sxEndless("asset_id,rack_name,total_u\n", sxRackRow, 1_000)
	defer stop2()
	rep, err := Intake{Reader: &sxWatched{src: src2}, Sink: &sxMemory{}, Plan: sxScalePlan(t, hpfStageSource(`"max_stage_bytes":10000000`), mappingJSON), Options: PageOptions{MaxRows: 100}}.Run(context.Background())
	if err != nil || len(rep.Datasets) != 1 || !rep.Datasets[0].Complete {
		t.Errorf("with room: %v %+v", err, rep)
	}
}

// hpfOverStore is a store whose receiving goes over the limit of the bytes a run stages.
type hpfOverStore struct{ *flwFake }

func (hpfOverStore) Receive(context.Context, RunLease, Intake) (IntakeReport, error) {
	return IntakeReport{}, &StageLimitError{Bytes: 2000, Limit: 1000}
}

// [REQ-1173]
func TestHpfTheRunnerEndsARunThatWentOverTheStageLimitAsCanceledWithItsReasonAndAdvancesNothing(t *testing.T) {
	k := flwKitOf(t)
	k.flow.Store = hpfOverStore{k.f}
	res, err := flwGo(k, context.Background(), nil)
	if err != nil || res.End.Stage != RunCanceled || res.End.Code != string(CodeGuardStop) || k.f.flwCalls("Advance:") != "" {
		t.Fatalf("the run came out as %+v: %v", res, err)
	}
	if reasons := GuardReasonsOf([]byte(res.End.Verdict)); len(reasons) != 1 || reasons[0].Code != GuardStageLimit || reasons[0].Bytes != 2000 || reasons[0].Limit != 1000 || !reasons[0].Stop {
		t.Errorf("the verdict: %q", res.End.Verdict)
	}
}
