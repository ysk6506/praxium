package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

// The tests of the service of the definition items over a real data folder (REQ-496): the definition store is the file of the folder, and the
// documents are the made-up ones of the import tests (impSource, impFeed, impMapping).

func diDesk(t *testing.T) (*itemsDesk, string, wiring) {
	t.Helper()
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	return &itemsDesk{dir: dir, d: d.deps}, dir, d
}

func diBody(s string) json.RawMessage { return json.RawMessage(s) }

// diNew is the change that makes a source and its mapping.
func diNew(source, mapping string) httpapi.ItemsInput {
	return httpapi.ItemsInput{Message: "make a source", Items: []httpapi.ItemInput{{Kind: "source", Name: "src_a", Body: diBody(source)}, {Kind: "mapping", Name: "m_a", Body: diBody(mapping)}}}
}

var (
	diBoth = httpapi.ItemsWho{ID: "ada", AllowConnection: true}
	diEdit = httpapi.ItemsWho{ID: "grace"}
)

func diProblemAt(ps []httpapi.ItemProblem, prefix string) *httpapi.ItemProblem {
	for i := range ps {
		if strings.HasPrefix(ps[i].Pointer, prefix) {
			return &ps[i]
		}
	}
	return nil
}

// [REQ-496] [REQ-438] [REQ-485]
// A folder with no definitions lists none; a source and its mapping are checked and stored in one set by a caller who may change a
// connection (a new source always is one), then listed with their tags and read with their documents and revisions; the set is the head
// the commands read, and a save that changes nothing makes no set.
func TestDefItemsAFirstSaveMakesTheSourceAndTheMappingOneSet(t *testing.T) {
	s, dir, d := diDesk(t)
	ctx := context.Background()
	if l, err := s.Items(ctx); err != nil || len(l.Items) != 0 || l.SetNo != 0 || l.SetHash == "" {
		t.Fatalf("a folder without definitions: %+v %v", l, err)
	}
	in := diNew(impSource("src_a", "ds_a"), impMapping("m_a", impFeed("f_a", "ds_a")))
	v, err := s.Check(ctx, in)
	if err != nil || len(v.Problems) != 0 || len(v.Items) != 2 || v.Items[0].Status != "new" || v.Items[0].Change != "connection" || !slices.Contains(v.Items[0].Reasons, "new_source") ||
		v.Items[1].Change != "mapping" {
		t.Fatalf("a check of a first change: %+v %v", v, err)
	}
	if _, err := s.Apply(ctx, in, diEdit); err == nil {
		t.Fatal("a new source was stored by a caller who may not change a connection")
	} else if need := new(httpapi.ItemsNeedConnection); !errors.As(err, &need) || need.Item != 0 || !slices.Contains(need.Reasons, "new_source") {
		t.Fatalf("the refusal of a new source: %v", err)
	}
	if head, _ := impItems(t, d, dir); head != 0 {
		t.Fatalf("a refused save made D-%d", head)
	}
	res, err := s.Apply(ctx, in, diBoth)
	if err != nil || !res.Changed || res.SetNo != 1 || len(res.Items) != 2 || res.Items[0].Revision != 1 || res.Items[0].ItemID == "" || res.SetHash == "" {
		t.Fatalf("a first save: %+v %v", res, err)
	}
	if head, items := impItems(t, d, dir); head != 1 || len(items) != 2 || items["source/src_a"].ItemID != res.Items[0].ItemID {
		t.Fatalf("the store after the save: D-%d %v", head, items)
	}
	l, err := s.Items(ctx)
	if err != nil || len(l.Items) != 2 || l.SetNo != 1 || l.SetHash != res.SetHash {
		t.Fatalf("the list: %+v %v", l, err)
	}
	var src httpapi.ItemInfo
	for _, it := range l.Items {
		if it.Kind == "source" {
			src = it
		}
	}
	if src.Disabled == nil || *src.Disabled || src.ETag() != `"r1"` {
		t.Errorf("the source in the list: %+v", src)
	}
	one, err := s.Item(ctx, src.ItemID)
	if err != nil || !strings.Contains(string(one.Body), "src_a") || len(one.History) != 1 || !one.History[0].Current || one.History[0].CreatedBy != "ada" || one.History[0].Message != "make a source" {
		t.Fatalf("one item: %+v %v", one, err)
	}
	if _, err := s.Item(ctx, "item-ffffffffffffffff"); !errors.As(err, new(*httpapi.ItemsMissing)) {
		t.Errorf("an item that is none: %v", err)
	}
	same := httpapi.ItemsInput{Items: []httpapi.ItemInput{{ItemID: src.ItemID, IfMatch: src.ETag(), Body: diBody(impSource("src_a", "ds_a"))}}}
	again, err := s.Apply(ctx, same, diEdit)
	if err != nil || again.Changed || again.Items[0].Status != "unchanged" || again.SetNo != 1 {
		t.Errorf("the same document again: %+v %v", again, err)
	}
}

// [REQ-439] [REQ-745] [REQ-496]
// What a change of a source touches decides who may save it: a change of the name of the source is the mapping's and an editor may make it,
// stopping a source is too, starting it again is a change of the connection that needs run_sources as well. The class and its reasons are
// told by the check before.
func TestDefItemsTheClassOfAChangeDecidesWhoMaySaveIt(t *testing.T) {
	s, _, _ := diDesk(t)
	ctx := context.Background()
	first, err := s.Apply(ctx, diNew(impSource("src_a", "ds_a"), impMapping("m_a", impFeed("f_a", "ds_a"))), diBoth)
	if err != nil {
		t.Fatal(err)
	}
	id, tag := first.Items[0].ItemID, httpapi.ItemETag(first.Items[0].Revision)
	named := strings.Replace(impSource("src_a", "ds_a"), `"adapter":"file"`, `"name":"Assets","adapter":"file"`, 1)
	res, err := s.Apply(ctx, httpapi.ItemsInput{Items: []httpapi.ItemInput{{ItemID: id, IfMatch: tag, Body: diBody(named)}}}, diEdit)
	if err != nil || !res.Changed || res.Items[0].Change != "mapping" || res.Items[0].Revision != 2 || res.SetNo != 2 {
		t.Fatalf("a rename by an editor: %+v %v", res, err)
	}
	stopped := strings.Replace(named, `"adapter":"file"`, `"disabled":true,"adapter":"file"`, 1)
	if res, err = s.Apply(ctx, httpapi.ItemsInput{Items: []httpapi.ItemInput{{ItemID: id, IfMatch: `"r2"`, Body: diBody(stopped)}}}, diEdit); err != nil || res.Items[0].Revision != 3 {
		t.Fatalf("stopping a source by an editor: %+v %v", res, err)
	}
	if l, _ := s.Items(ctx); !func() bool {
		for _, it := range l.Items {
			if it.Name == "src_a" && it.Kind == "source" {
				return it.Disabled != nil && *it.Disabled
			}
		}
		return false
	}() {
		t.Error("the list does not say that the source is stopped")
	}
	again := httpapi.ItemsInput{Items: []httpapi.ItemInput{{ItemID: id, IfMatch: `"r3"`, Body: diBody(named)}}}
	v, err := s.Check(ctx, again)
	if err != nil || len(v.Problems) != 0 || v.Items[0].Change != "connection" || v.Items[0].Reasons[0] != "enabled" {
		t.Fatalf("a check of starting it again: %+v %v", v, err)
	}
	if _, err = s.Apply(ctx, again, diEdit); !errors.As(err, new(*httpapi.ItemsNeedConnection)) {
		t.Fatalf("starting it again by an editor: %v", err)
	}
	if res, err = s.Apply(ctx, again, diBoth); err != nil || res.Items[0].Revision != 4 || res.Items[0].Change != "connection" {
		t.Fatalf("starting it again by both: %+v %v", res, err)
	}
}

// [REQ-496] [REQ-438]
// An item that exists is stored with the tag it was read with (a newer revision is told with its tag, a missing tag is a field that is
// needed); a new item whose name an item of its kind has is refused with that item; an id that is no source or mapping is not found; the
// same name in another kind is no clash.
func TestDefItemsTheTagTheNameAndTheIdAreChecked(t *testing.T) {
	s, _, _ := diDesk(t)
	ctx := context.Background()
	first, err := s.Apply(ctx, httpapi.ItemsInput{Items: []httpapi.ItemInput{{Kind: "source", Name: "src_a", Body: diBody(impSource("src_a", "ds_a"))},
		{Kind: "mapping", Name: "src_a", Body: diBody(impMapping("src_a", impFeed("f_a", "ds_a")))}}}, diBoth)
	if err != nil || first.Items[0].Name != first.Items[1].Name || first.Items[0].Kind == first.Items[1].Kind {
		t.Fatalf("a source and a mapping of one name: %+v %v", first, err)
	}
	id := first.Items[0].ItemID
	named := strings.Replace(impSource("src_a", "ds_a"), `"adapter":"file"`, `"name":"Assets","adapter":"file"`, 1)
	if _, err = s.Apply(ctx, httpapi.ItemsInput{Items: []httpapi.ItemInput{{ItemID: id, IfMatch: `"r1"`, Body: diBody(named)}}}, diEdit); err != nil {
		t.Fatal(err)
	}
	_, err = s.Apply(ctx, httpapi.ItemsInput{Items: []httpapi.ItemInput{{ItemID: id, IfMatch: `"r1"`, Body: diBody(impSource("src_a", "ds_a"))}}}, diEdit)
	if st := new(httpapi.ItemsStale); !errors.As(err, &st) || st.Current != `"r2"` || st.ItemID != id || st.Item != 0 {
		t.Errorf("an old tag: %v", err)
	}
	if _, err = s.Apply(ctx, httpapi.ItemsInput{Items: []httpapi.ItemInput{{ItemID: id, Body: diBody(named)}}}, diEdit); err == nil ||
		diProblemAt(err.(*httpapi.ItemsInvalid).Problems, "/items/0/if_match") == nil {
		t.Errorf("no tag: %v", err)
	}
	_, err = s.Apply(ctx, httpapi.ItemsInput{Items: []httpapi.ItemInput{{Kind: "source", Name: "src_a", Body: diBody(impSource("src_a", "ds_a"))}}}, diBoth)
	if tk := new(httpapi.ItemsNameTaken); !errors.As(err, &tk) || tk.ItemID != id || tk.Kind != "source" {
		t.Errorf("a name that is taken: %v", err)
	}
	if _, err = s.Apply(ctx, httpapi.ItemsInput{Items: []httpapi.ItemInput{{ItemID: "item-ffffffffffffffff", IfMatch: `"r1"`, Body: diBody(named)}}}, diBoth); !errors.As(err, new(*httpapi.ItemsMissing)) {
		t.Errorf("an id that is none: %v", err)
	}
	v, _ := s.Check(ctx, httpapi.ItemsInput{Items: []httpapi.ItemInput{{Kind: "mapping", Name: "src_a", Body: diBody(impMapping("src_a", impFeed("f_b", "ds_a")))}, {ItemID: id, IfMatch: `"r1"`, Body: diBody(named)}}})
	if diProblemAt(v.Problems, "/items/0/name") == nil || diProblemAt(v.Problems, "/items/1/if_match") == nil || v.Problems[0].Code == "" {
		t.Errorf("a check tells the clash and the old tag as problems: %+v", v.Problems)
	}
}

// [REQ-496] [REQ-440]
// A document is judged before anything is stored and each problem is told at its place in the body of the request: a value of a secret
// (without repeating it), an id that is not the name of the item, a kind that is none, a document that is not an object, and the same item
// twice. Nothing is stored.
func TestDefItemsEveryProblemIsToldAtItsPlaceAndNothingIsStored(t *testing.T) {
	s, dir, d := diDesk(t)
	ctx := context.Background()
	withSecret := strings.Replace(impSource("src_a", "ds_a"), `{"name":"asset_id"}`, `{"name":"asset_id","note":"password=hunter2hunter2"}`, 1)
	in := httpapi.ItemsInput{Items: []httpapi.ItemInput{
		{Kind: "source", Name: "src_a", Body: diBody(withSecret)},
		{Kind: "mapping", Name: "m_a", Body: diBody(impMapping("m_other", impFeed("f_a", "ds_a")))},
		{Kind: "overlay", Name: "x", Body: diBody(`{}`)},
		{Kind: "mapping", Name: "m_b", Body: diBody(`[1]`)},
		{Kind: "mapping", Name: "m_b", Body: diBody(impMapping("m_b", impFeed("f_b", "ds_a")))},
	}}
	_, err := s.Apply(ctx, in, diBoth)
	var bad *httpapi.ItemsInvalid
	if !errors.As(err, &bad) {
		t.Fatalf("a change with problems: %v", err)
	}
	if p := diProblemAt(bad.Problems, "/items/0/body/datasets/0/columns/0/note"); p == nil || p.Code != "definition.secret.name_value" || p.Item != 0 || p.Document != "source" || p.Params["name"] == nil {
		t.Errorf("the value of a secret: %+v", bad.Problems)
	}
	if p := diProblemAt(bad.Problems, "/items/1/body/id"); p == nil || p.Params["expected"] != "m_a" {
		t.Errorf("an id that is not the name: %+v", bad.Problems)
	}
	for _, at := range []string{"/items/2/kind", "/items/3/body", "/items/4/item_id"} {
		if diProblemAt(bad.Problems, at) == nil {
			t.Errorf("no problem at %s: %+v", at, bad.Problems)
		}
	}
	if strings.Contains(bad.Error(), "hunter2") {
		t.Errorf("the value of a secret is told back: %s", bad.Error())
	}
	for _, p := range bad.Problems {
		if strings.Contains(p.Message, "hunter2") || strings.Contains(strings.Join(mapKeys(p.Params), " "), "hunter2") {
			t.Errorf("the value of a secret is in a problem: %+v", p)
		}
	}
	if head, _ := impItems(t, d, dir); head != 0 {
		t.Errorf("a refused change made D-%d", head)
	}
}

func mapKeys(m map[string]any) []string {
	out := []string{}
	for k, v := range m {
		out = append(out, k)
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// [REQ-438] [REQ-496]
// Every source and mapping of the store is compiled with the change laid over it: a source that loses a column its mapping reads is refused
// with the problem in the mapping that is not in the change (item -1, its place under /definitions), and the source and the mapping that
// read it can be mended in one change.
func TestDefItemsTheWholeSetIsCompiledAndASourceAndItsMappingAreMendedTogether(t *testing.T) {
	s, dir, d := diDesk(t)
	ctx := context.Background()
	first, err := s.Apply(ctx, diNew(impSource("src_a", "ds_a"), impMapping("m_a", impFeed("f_a", "ds_a"))), diBoth)
	if err != nil {
		t.Fatal(err)
	}
	srcID, mapID := first.Items[0].ItemID, first.Items[1].ItemID
	renamed := `{"version":1,"id":"src_a","adapter":"file","datasets":[{"id":"ds_a","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"}]}]}`
	only := httpapi.ItemsInput{Items: []httpapi.ItemInput{{ItemID: srcID, IfMatch: `"r1"`, Body: diBody(renamed)}}}
	v, err := s.Check(ctx, only)
	if err != nil || len(v.Problems) == 0 {
		t.Fatalf("a check of a source that loses a column: %+v %v", v, err)
	}
	p := diProblemAt(v.Problems, "/definitions/mapping/m_a/")
	if p == nil || p.Item != -1 || p.Document != "mapping" || p.Params["name"] != "m_a" {
		t.Errorf("the problem is in the stored mapping: %+v", v.Problems)
	}
	var bad *httpapi.ItemsInvalid
	if _, err = s.Apply(ctx, only, diBoth); !errors.As(err, &bad) || len(bad.Problems) == 0 {
		t.Fatalf("an apply of it: %v", err)
	}
	if head, _ := impItems(t, d, dir); head != 1 {
		t.Fatalf("a refused change made D-%d", head)
	}
	mended := strings.ReplaceAll(impFeed("f_a", "ds_a"), `"column":"serial_number"`, `"column":"serial"`)
	both := httpapi.ItemsInput{Message: "rename a column", Items: []httpapi.ItemInput{{ItemID: srcID, IfMatch: `"r1"`, Body: diBody(renamed)},
		{ItemID: mapID, IfMatch: `"r1"`, Body: diBody(impMapping("m_a", mended))}}}
	if v, err = s.Check(ctx, both); err != nil || len(v.Problems) != 0 {
		t.Fatalf("a check of both: %+v %v", v, err)
	}
	res, err := s.Apply(ctx, both, diBoth)
	if err != nil || !res.Changed || res.SetNo != 2 || res.Items[0].Revision != 2 || res.Items[1].Revision != 2 {
		t.Fatalf("a source and its mapping mended in one change: %+v %v", res, err)
	}
	if head, items := impItems(t, d, dir); head != 2 || !strings.Contains(string(items["mapping/m_a"].Body), `"column":"serial"`) {
		t.Errorf("the store after it: D-%d %v", head, items)
	}
}

// [REQ-496]
// A save takes the lock of the folder for its length: while another praxium holds it the save says so and stores nothing, and it goes through
// when the lock is let go.
func TestDefItemsASaveWaitsForNoOneAndSaysWhoHoldsTheFolder(t *testing.T) {
	s, dir, d := diDesk(t)
	disk, err := openDefinitionsDisk(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := disk.Lock()
	if err != nil {
		t.Fatal(err)
	}
	in := diNew(impSource("src_a", "ds_a"), impMapping("m_a", impFeed("f_a", "ds_a")))
	if _, err = s.Apply(context.Background(), in, diBoth); !errors.As(err, new(*httpapi.ItemsBusy)) {
		t.Fatalf("a save while the folder is held: %v", err)
	}
	if err = unlock(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Apply(context.Background(), in, diBoth); err != nil {
		t.Fatalf("a save after the lock is let go: %v", err)
	}
	if head, _ := impItems(t, d, dir); head != 1 {
		t.Errorf("D-%d", head)
	}
}

// [REQ-446]
// A preview of a stored mapping by the rows of a sample: the rows that became records, the feed that gives a key to the rows that have its
// parts, the row that lacks them as a problem with its place and its key, the row that repeats a natural key, and what a sample cannot tell.
// A dataset that is none and too many rows are refused, and a preview stores nothing.
func TestDefItemsAPreviewComputesFromTheRowsAndStoresNothing(t *testing.T) {
	s, dir, d := diDesk(t)
	ctx := context.Background()
	if _, err := s.Apply(ctx, diNew(impSource("src_a", "ds_a"), impMapping("m_a", impFeed("f_a", "ds_a"))), diBoth); err != nil {
		t.Fatal(err)
	}
	rows := []json.RawMessage{
		diBody(`{"asset_id":"a-1","serial_number":"s-1","manufacturer":"acme"}`),
		diBody(`{"asset_id":"a-2","serial_number":"s-2","manufacturer":"acme"}`),
		diBody(`{"asset_id":"a-3","manufacturer":"acme"}`),
		diBody(`{"asset_id":"a-1","serial_number":"s-1","manufacturer":"acme"}`),
		diBody(`{"serial_number":"s-9"}`),
	}
	res, err := s.Preview(ctx, httpapi.PreviewInput{Samples: map[string][]json.RawMessage{"ds_a": rows}, MaxRows: 200})
	if err != nil {
		t.Fatal(err)
	}
	if res.SourceID != "src_a" || res.MappingID != "m_a" || len(res.Datasets) != 1 {
		t.Fatalf("the preview: %+v", res)
	}
	ds := res.Datasets[0]
	if ds.Rows != 5 || ds.Records != 3 || ds.Unreadable != 1 || ds.DuplicateKeys != 1 || len(ds.Feeds) != 1 || ds.Feeds[0].Feed != "f_a" || ds.Feeds[0].Keyed != 2 || ds.Feeds[0].Distinct != 2 ||
		ds.Feeds[0].NoIdentity != 1 || ds.Feeds[0].ObjectType != "PhysicalServer" {
		t.Errorf("the dataset: %+v", ds)
	}
	var missing *httpapi.PreviewProblem
	for i, p := range res.Problems {
		if p.Kind == "missing_identity" {
			missing = &res.Problems[i]
		}
	}
	if missing == nil || missing.Row != 3 || missing.Feed != "f_a" || missing.Dataset != "ds_a" || missing.Key == "" {
		t.Errorf("the problems: %+v", res.Problems)
	}
	if len(res.Unchecked) != 3 || res.MaxRows != 200 {
		t.Errorf("what a sample cannot tell: %+v", res)
	}
	// a changed mapping is previewed before it is stored
	changed := strings.Replace(impFeed("f_a", "ds_a"), `"identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial_number"}],"priority":1}]`,
		`"identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"asset_id"}],"priority":1}]`, 1)
	res, err = s.Preview(ctx, httpapi.PreviewInput{Items: []httpapi.ItemInput{{Kind: "mapping", Name: "m_a", Body: diBody(impMapping("m_a", changed))}, {Kind: "mapping", Name: "m_c",
		Body: diBody(impMapping("m_c", strings.Replace(impFeed("f_c", "ds_a"), "f_c", "f_c", 1)))}}, MappingID: "m_a", Samples: map[string][]json.RawMessage{"ds_a": rows}, MaxRows: 200})
	if err != nil {
		t.Fatalf("a preview of a mapping that is not stored: %v", err)
	}
	if f := res.Datasets[0].Feeds[0]; f.Keyed != 3 || f.Distinct != 3 || f.NoIdentity != 0 {
		t.Errorf("the changed mapping keys by another column: %+v", f)
	}
	if _, err = s.Preview(ctx, httpapi.PreviewInput{Samples: map[string][]json.RawMessage{"ds_none": rows}, MaxRows: 200}); !errors.As(err, new(*httpapi.ItemsInvalid)) {
		t.Errorf("a dataset that is none: %v", err)
	}
	if _, err = s.Preview(ctx, httpapi.PreviewInput{Samples: map[string][]json.RawMessage{"ds_a": rows}, MaxRows: 2}); !errors.As(err, new(*httpapi.ItemsInvalid)) {
		t.Errorf("too many rows: %v", err)
	}
	if _, err = s.Preview(ctx, httpapi.PreviewInput{MappingID: "m_none", Samples: map[string][]json.RawMessage{"ds_a": rows}, MaxRows: 200}); !errors.As(err, new(*httpapi.ItemsInvalid)) {
		t.Errorf("a mapping that is none: %v", err)
	}
	if head, _ := impItems(t, d, dir); head != 1 {
		t.Errorf("a preview made D-%d", head)
	}
}

// [REQ-478] [REQ-446]
// A mapping of the datasets of two sources has a plan for each source: a preview by the samples of the datasets of one source is of that
// source's plan, and one with samples of both or of neither is refused with a sentence that says what to give.
func TestDefItemsAPreviewOfAMappingOfTwoSourcesIsOfTheSourceTheSamplesAreOf(t *testing.T) {
	s, _, _ := diDesk(t)
	ctx := context.Background()
	in := httpapi.ItemsInput{Message: "a mapping of two sources", Items: []httpapi.ItemInput{
		{Kind: "source", Name: "src_a", Body: diBody(impSource("src_a", "ds_a"))},
		{Kind: "source", Name: "src_b", Body: diBody(impSource("src_b", "ds_b"))},
		{Kind: "mapping", Name: "m_ab", Body: diBody(impMapping("m_ab", impFeed("f_a", "src_a.ds_a"), impFeed("f_b", "src_b.ds_b")))},
	}}
	if _, err := s.Apply(ctx, in, diBoth); err != nil {
		t.Fatal(err)
	}
	rows := []json.RawMessage{diBody(`{"asset_id":"a-1","serial_number":"s-1","manufacturer":"acme"}`)}
	res, err := s.Preview(ctx, httpapi.PreviewInput{MappingID: "m_ab", Samples: map[string][]json.RawMessage{"ds_b": rows}, MaxRows: 200})
	if err != nil || res.SourceID != "src_b" || res.MappingID != "m_ab" {
		t.Fatalf("a preview of the samples of the second source: %+v %v", res, err)
	}
	for _, samples := range []map[string][]json.RawMessage{{"ds_a": rows, "ds_b": rows}, {}} {
		if _, err = s.Preview(ctx, httpapi.PreviewInput{MappingID: "m_ab", Samples: samples, MaxRows: 200}); !errors.As(err, new(*httpapi.ItemsInvalid)) {
			t.Errorf("samples %v: want a refusal, got %v", len(samples), err)
		}
	}
}
