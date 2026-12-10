package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The objectives, the alert rules, the edge definitions and the type overlays are written by proposals, read with a tag, compared by revision and chosen from the
// catalogs (ADR-0222). Every name these tests add starts with dk. The kinds are a fake that checks the one field the tests look at; the real checks are tested where
// they are (defkinds, cmd/praxium).

type dkKinds struct{}

var dkInfos = []httpapi.DefinitionKindInfo{
	{Name: definitions.KindObjective, Prefix: "ob.", Collection: "/v1/objectives"},
	{Name: definitions.KindAlertRule, Prefix: "al.", Collection: "/v1/alert-rules"},
	{Name: definitions.KindEdgeDefinition, Prefix: "ed.", Collection: "/v1/edge-definitions"},
	{Name: model.OverlayKind, Prefix: "ov.", Collection: "/v1/type-overlays"},
}

func (dkKinds) Kinds() []httpapi.DefinitionKindInfo { return dkInfos }

func (dkKinds) Catalogs() []httpapi.DefinitionCatalog {
	return []httpapi.DefinitionCatalog{{Name: "receive-modes", Description: "How a run reads a dataset.", Items: []httpapi.DefinitionCatalogItem{
		{ID: "incremental", Description: "Reads what is new."}, {ID: "snapshot", Description: "Reads the whole dataset.", Fields: []httpapi.DefinitionCatalogField{{Name: "natural_key", Required: true}}},
	}}}
}

// Plan takes a document that is an object with a severity of info, warning or critical; the name of the item is its id.
func (dkKinds) Plan(_ context.Context, kind, name string, body json.RawMessage, remove bool) (httpapi.DefinitionPlan, error) {
	var info httpapi.DefinitionKindInfo
	for _, k := range dkInfos {
		if k.Name == kind {
			info = k
		}
	}
	if remove {
		return httpapi.DefinitionPlan{Name: name, Title: "remove " + name, Changes: []definitions.Change{{ItemID: info.Prefix + name, Kind: kind, Name: name, Remove: true}}}, nil
	}
	var doc struct {
		ID       string `json:"id"`
		Severity string `json:"severity"`
	}
	_ = json.Unmarshal(body, &doc)
	if name == "" {
		name = doc.ID
	}
	if doc.ID == "" {
		var whole map[string]any
		_ = json.Unmarshal(body, &whole)
		doc.ID, whole["id"] = name, name
		body, _ = json.Marshal(whole)
	}
	var problems []httpapi.DocProblem
	if doc.ID != name {
		problems = append(problems, httpapi.DocProblem{Pointer: "/id", Code: "dk.id.name_mismatch", Params: map[string]any{"name": name, "id": doc.ID}, Message: "the id is not the name"})
	}
	if doc.Severity != "info" && doc.Severity != "warning" && doc.Severity != "critical" {
		problems = append(problems, httpapi.DocProblem{Pointer: "/severity", Code: "objective.severity.value", Params: map[string]any{"allowed": []string{"info", "warning", "critical"}}, Message: "the severity is one of info, warning, critical"})
	}
	if len(problems) > 0 {
		return httpapi.DefinitionPlan{Name: name, Problems: problems}, nil
	}
	norm, err := definitions.NormalizeBody(body)
	if err != nil {
		return httpapi.DefinitionPlan{}, err
	}
	return httpapi.DefinitionPlan{Name: name, Title: kind + " " + name, Changes: []definitions.Change{{ItemID: info.Prefix + name, Kind: kind, Name: name, SchemaVersion: 1, Body: norm}}}, nil
}

func dkNew(t *testing.T, solo bool) *dfcEnv {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	svc, err := definitions.New(definitions.Config{Store: definitions.NewMemoryStore(), Clock: clock, IDs: kernel.NewSequentialIDs()})
	if err != nil {
		t.Fatal(err)
	}
	ch := &httpapi.DefinitionChanges{Svc: svc, Assess: func(_ context.Context, entries []definitions.BranchEntry) (proposalcheck.Risk, error) {
		return proposalcheck.Assess(proposalcheck.Input{Entries: entries}), nil
	}}
	person := func(roles ...access.Role) dfcWho { return dfcWho{access.SubjectPerson, roles} }
	authn := dfcAuthn{"ed1": person(access.RoleEditor), "both": person(access.RoleEditor, access.RoleApprover), "viewer": person(access.RoleViewer)}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: authn, Clock: clock, IDs: kernel.NewSequentialIDs(), DefinitionKinds: dkKinds{},
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test", Changes: httpapi.StaticChanges(ch), SoloApproval: solo})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &dfcEnv{t: t, handler: srv.Handler(), logs: logs, svc: svc, v: contractValidator(t)}
}

const (
	dkObjectives = "/v1/objectives"
	dkObjective  = "/v1/objectives/{objective_id}"
)

func dkDoc() string { return dkDocWith("warning") }

func dkDocWith(severity string) string { return dkShape(`"id":"dk-fresh",`, severity) }

// dkShape is a document of an objective of the shape the contract says, with the severity the tests change.
func dkShape(id, severity string) string {
	return `{` + id + `"target":{"kind":"feed","id":"feed_servers"},"kind":"freshness","threshold":{"within":"36h"},"period":"28d","allowed_miss":0.05,"severity":"` + severity + `"}`
}

// [REQ-1271] A catalog is a list of what a document may hold, with the fields each value reads; a name that is not a catalog is not found, and the index lists the names.
func TestDkCatalogOfTheDefinitionsIsAListOfValues(t *testing.T) {
	e := dkNew(t, true)
	st, out := e.call("viewer", "GET", "/v1/catalog/receive-modes", "/v1/catalog/{catalog_name}", "")
	items, _ := out["data"].([]any)
	if st != 200 || len(items) != 2 {
		t.Fatalf("a catalog: %d %v", st, out)
	}
	snap := items[1].(map[string]any)
	fields := snap["fields"].([]any)
	if snap["id"] != "snapshot" || len(fields) != 1 || fields[0].(map[string]any)["required"] != true || snap["applies_to"] == nil || snap["attributes"] == nil {
		t.Fatalf("an item of a catalog: %v", snap)
	}
	_, out2 := e.call("viewer", "GET", "/v1/catalog/receive-modes?filter[id][prefix]=snap", "/v1/catalog/{catalog_name}", "")
	if one, _ := out2["data"].([]any); len(one) != 1 || one[0].(map[string]any)["id"] != "snapshot" {
		t.Fatalf("a catalog is narrowed by the id: %v", out2)
	}
	if meta := out["meta"].(map[string]any); meta["catalog"] != "receive-modes" {
		t.Fatalf("the meta says the catalog: %v", meta)
	}
	if st, _ := e.call("viewer", "GET", "/v1/catalog/no-such-catalog", "/v1/catalog/{catalog_name}", ""); st != 404 {
		t.Fatalf("a name that is not a catalog: %d", st)
	}
	_, idx := e.call("viewer", "GET", "/v1/catalog", "/v1/catalog", "")
	names := ""
	for _, r := range idx["data"].([]any) {
		names += r.(map[string]any)["name"].(string) + " "
	}
	if !strings.Contains(names, "receive-modes") || !strings.Contains(names, "link-meanings") {
		t.Fatalf("the index lists the catalogs of the definitions with the others: %s", names)
	}
}

// [REQ-1272] A check says each problem at the pointer of its field with a code and the values of its sentence, and stores nothing.
func TestDkValidateTellsTheFieldTheCodeAndTheValues(t *testing.T) {
	e := dkNew(t, true)
	st, out := e.call("viewer", "POST", dkObjectives+":validate", dkObjectives+":validate", dkDocWith("loud"))
	d := dfcData(out)
	ps, _ := d["problems"].([]any)
	if st != 200 || d["valid"] != false || len(ps) != 1 {
		t.Fatalf("a check of a wrong document: %d %v", st, out)
	}
	p := ps[0].(map[string]any)
	if p["pointer"] != "/severity" || p["code"] != "objective.severity.value" || p["params"].(map[string]any)["allowed"] == nil || p["message"] == "" {
		t.Fatalf("the problem: %v", p)
	}
	st, out = e.call("viewer", "POST", dkObjectives+":validate", dkObjectives+":validate", dkDoc())
	if d = dfcData(out); st != 200 || d["valid"] != true || d["item_id"] != "ob.dk-fresh" || len(d["problems"].([]any)) != 0 {
		t.Fatalf("a check of a right document: %d %v", st, out)
	}
	if ids := qcHead(t, e); len(ids) != 0 {
		t.Fatalf("a check stores nothing: %v", ids)
	}
}

// [REQ-1273] A write is a proposal: where the caller may not approve it, it waits (202) and nothing is stored; where the caller may, it is merged (201) and the answer holds the
// document with its tag. A document that is wrong is refused with its problems at their pointers, and an item that is there is not added twice.
func TestDkWriteIsAProposalOfTheDefinitions(t *testing.T) {
	e := dkNew(t, false)
	st, out := e.call("ed1", "POST", dkObjectives, dkObjectives, dkDoc())
	d := dfcData(out)
	if st != 202 || d["state"] != "in_review" || dfcStr(d, "risk_grade") == "" || d["item"] != nil || dfcStr(d, "proposal_id") == "" {
		t.Fatalf("a save with no solo approval waits: %d %v", st, out)
	}
	if ids := qcHead(t, e); len(ids) != 0 {
		t.Fatalf("nothing is stored before the merge: %v", ids)
	}
	s := dkNew(t, true)
	st, out = s.call("both", "POST", dkObjectives, dkObjectives, dkDoc())
	d = dfcData(out)
	item, _ := d["item"].(map[string]any)
	if st != 201 || d["state"] != "merged" || item["etag"] != `"r1"` || item["item_id"] != "ob.dk-fresh" || d["set_no"] == nil {
		t.Fatalf("a save by a caller who approves: %d %v", st, out)
	}
	if ids := qcHead(t, s); len(ids) != 1 || ids[0] != "ob.dk-fresh" {
		t.Fatalf("the item is in the head: %v", ids)
	}
	if st, out = s.call("both", "POST", dkObjectives, dkObjectives, dkDoc()); st != 409 {
		t.Fatalf("an item that is there is not added twice: %d %v", st, out)
	}
	st, out = s.call("both", "POST", dkObjectives, dkObjectives, dkDocWith("loud"))
	errs, _ := out["errors"].([]any)
	if st != 422 || len(errs) != 1 || errs[0].(map[string]any)["pointer"] != "/severity" || errs[0].(map[string]any)["code"] != "objective.severity.value" {
		t.Fatalf("a wrong document is refused at its field: %d %v", st, out)
	}
	if st, _ = s.call("viewer", "POST", dkObjectives, dkObjectives, dkDoc()); st != 403 {
		t.Fatalf("a viewer does not write: %d", st)
	}
}

// [REQ-1275] A read gives the tag of the revision; a replace and a removal need it as If-Match (428 without, 412 when the item changed since) and a document that is as it was
// makes no proposal.
func TestDkIfMatchGuardsAReplaceAndARemoval(t *testing.T) {
	e := dkNew(t, true)
	e.call("both", "POST", dkObjectives, dkObjectives, dkDoc())
	one := dkObjectives + "/dk-fresh"
	st, out := e.call("viewer", "GET", one, dkObjective, "")
	d := dfcData(out)
	if st != 200 || d["etag"] != `"r1"` || d["document"].(map[string]any)["severity"] != "warning" {
		t.Fatalf("a read: %d %v", st, out)
	}
	if st, _ = e.call("both", "PUT", one, dkObjective, dkDocWith("critical")); st != 428 {
		t.Fatalf("a replace without If-Match: %d", st)
	}
	e.ifMatch = `"r9"`
	if st, out = e.call("both", "PUT", one, dkObjective, dkDocWith("critical")); st != 412 {
		t.Fatalf("a replace with a stale tag: %d %v", st, out)
	}
	e.ifMatch = `"r1"`
	st, out = e.call("both", "PUT", one, dkObjective, dkDocWith("critical"))
	d = dfcData(out)
	if item, _ := d["item"].(map[string]any); st != 200 || d["state"] != "merged" || item["etag"] != `"r2"` {
		t.Fatalf("a replace with the tag read: %d %v", st, out)
	}
	e.ifMatch = `"r1"`
	if st, _ = e.call("both", "PUT", one, dkObjective, dkDocWith("info")); st != 412 {
		t.Fatalf("the tag of the first revision is stale now: %d", st)
	}
	e.ifMatch = `"r2"`
	st, out = e.call("both", "PUT", one, dkObjective, dkShape("", "critical"))
	if d = dfcData(out); st != 200 || d["state"] != "unchanged" || d["proposal_id"] != nil {
		t.Fatalf("a document that is as it was (the id is the one of the path): %d %v", st, out)
	}
	e.ifMatch = `"r1"`
	if st, _ = e.call("both", "DELETE", one, dkObjective, ""); st != 412 {
		t.Fatalf("a removal with a stale tag: %d", st)
	}
	e.ifMatch = `"r2"`
	if st, out = e.call("both", "DELETE", one, dkObjective, ""); st != 200 || dfcData(out)["state"] != "merged" {
		t.Fatalf("a removal: %d %v", st, out)
	}
	if ids := qcHead(t, e); len(ids) != 0 {
		t.Fatalf("the head has no item now: %v", ids)
	}
	if st, _ = e.call("both", "DELETE", one, dkObjective, ""); st != 404 {
		t.Fatalf("a removal of an item that is gone: %d", st)
	}
}

// [REQ-1276] The revisions of an item are listed (the newest first, with the one the head holds), each can be read with its document, and two of them are compared by the pointer of
// each value that differs; a removed item keeps its history.
func TestDkHistoryAndDiffOfAnItem(t *testing.T) {
	e := dkNew(t, true)
	e.call("both", "POST", dkObjectives, dkObjectives, dkDoc())
	one := dkObjectives + "/dk-fresh"
	e.ifMatch = `"r1"`
	e.call("both", "PUT", one, dkObjective, dkDocWith("critical"))
	e.ifMatch = ""
	list := "/v1/definition-items/{item_id}/revisions"
	st, out := e.call("viewer", "GET", "/v1/definition-items/ob.dk-fresh/revisions", list, "")
	revs, _ := out["data"].([]any)
	if st != 200 || len(revs) != 2 || revs[0].(map[string]any)["revision"] != 2.0 || revs[0].(map[string]any)["current"] != true || revs[1].(map[string]any)["current"] != false {
		t.Fatalf("the revisions: %d %v", st, out)
	}
	// a list of the revisions is narrowed and ordered as the other lists are
	_, out = e.call("viewer", "GET", "/v1/definition-items/ob.dk-fresh/revisions?filter[current][equals]=true", list, "")
	if cur, _ := out["data"].([]any); len(cur) != 1 || cur[0].(map[string]any)["revision"] != 2.0 {
		t.Fatalf("the revision the head holds: %v", out)
	}
	_, out = e.call("viewer", "GET", "/v1/definition-items/ob.dk-fresh/revisions?sort=revision", list, "")
	if asc, _ := out["data"].([]any); len(asc) != 2 || asc[0].(map[string]any)["revision"] != 1.0 {
		t.Fatalf("the oldest first: %v", out)
	}
	st, out = e.call("viewer", "GET", "/v1/definition-items/ob.dk-fresh/revisions/1", list+"/{revision}", "")
	if d := dfcData(out); st != 200 || d["document"].(map[string]any)["severity"] != "warning" || d["etag"] != `"r1"` {
		t.Fatalf("one revision: %d %v", st, out)
	}
	if st, _ = e.call("viewer", "GET", "/v1/definition-items/ob.dk-fresh/revisions/7", list+"/{revision}", ""); st != 404 {
		t.Fatalf("a revision it never had: %d", st)
	}
	diff := "/v1/definition-items/{item_id}/diff"
	st, out = e.call("viewer", "GET", "/v1/definition-items/ob.dk-fresh/diff?from=1", diff, "")
	d := dfcData(out)
	cs, _ := d["changes"].([]any)
	if st != 200 || d["same"] != false || len(cs) != 1 {
		t.Fatalf("a diff to the head: %d %v", st, out)
	}
	if c := cs[0].(map[string]any); c["pointer"] != "/severity" || c["op"] != "replace" || c["before"] != "warning" || c["after"] != "critical" {
		t.Fatalf("the change: %v", c)
	}
	if _, out = e.call("viewer", "GET", "/v1/definition-items/ob.dk-fresh/diff?from=2&to=2", diff, ""); dfcData(out)["same"] != true {
		t.Fatalf("a revision is the same as itself: %v", out)
	}
	if st, _ = e.call("viewer", "GET", "/v1/definition-items/ob.dk-fresh/diff", diff, ""); st != 422 && st != 400 {
		t.Fatalf("a diff needs from: %d", st)
	}
	if st, _ = e.call("viewer", "GET", "/v1/definition-items/ob.dk-none/revisions", list, ""); st != 404 {
		t.Fatalf("an item that never was: %d", st)
	}
	e.ifMatch = `"r2"`
	e.call("both", "DELETE", one, dkObjective, "")
	if _, out = e.call("viewer", "GET", "/v1/definition-items/ob.dk-fresh/revisions", list, ""); out["meta"].(map[string]any)["current_revision"] != 0.0 || len(out["data"].([]any)) != 2 {
		t.Fatalf("a removed item keeps its history: %v", out)
	}
}
