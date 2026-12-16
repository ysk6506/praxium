package defkinds_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/defkinds"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The sample documents are made up (example.test, no real data). Each is a document a screen could send.
var samples = map[string]string{
	"source": `{"id":"src_inventory","name":"Inventory","adapter":"http","rank":1,
	 "connection":{"base_url":"https://api.example.test","timeout_seconds":30,"auth":{"kind":"bearer","credential":{"secret_id":"sec_inventory"}}},
	 "schedule":{"every":"6h"},
	 "datasets":[{"id":"servers","kind":"raw","receive_mode":"snapshot","natural_key":["serial"],"deletion":"absent_in_full",
	   "request":{"path":"/v1/servers","query":{"state":"all"}},"records_path":"items",
	   "pagination":{"kind":"page","page_param":"page","size_param":"size","size":100,"first_page":1},
	   "columns":[{"name":"serial","paths":["serial"]},{"name":"rack","paths":["rack"],"optional":true,"sensitivity":"open"},{"name":"owner","paths":["owner"],"sensitivity":"restricted"}]}]}`,
	"mapping": `{"id":"map_inventory",
	 "refinements":[{"id":"servers_clean","input":"servers","ops":[{"op":"replace","column":"serial","function":"upper"},{"op":"filter","column":"serial","not_empty":true}]}],
	 "feeds":[{"id":"feed_servers","dataset":"servers_clean","object_type":"PhysicalServer","basis":"observed","creates_objects":true,
	   "identity":[{"scheme":"serial_number","column":"serial"}],"attributes":[{"attribute":"name","column":"serial"}]}]}`,
	"objective":           `{"id":"fresh-servers","target":{"kind":"feed","id":"feed_servers"},"kind":"freshness","threshold":{"within":"36h"},"period":"28d","allowed_miss":0.05,"severity":"warning"}`,
	"identity_exceptions": `{"type":"PhysicalServer","rows":[{"pair":["obj_00000000000000000000000000000001","obj_00000000000000000000000000000002"],"verdict":"same","reason":"the same server","keys":[{"object":"obj_00000000000000000000000000000001","scheme":"serial_number","value":"SN-0001"}]}]}`,
	"alert_rule":          `{"id":"servers-failing","kind":"run_failed","severity":"critical","route":"default","match":{"resource_kind":"source","resource_id":"src_inventory"}}`,
	"edge_definition":     `{"id":"rack-of","title":"Rack of a server","description":"A server is mounted in a rack.","sql":"SELECT s.id AS src, r.id AS dst FROM machine s JOIN rack r ON r.id = s.rack_id"}`,
	"saved_query":         `{"id":"servers-in-rack","title":"Servers in a rack","description":"Takes the name of a rack and gives the serial of each server mounted in it.","sql":"SELECT serial, name FROM machine WHERE name = :rack_name ORDER BY serial","params":[{"name":"rack_name","type":"string","description":"The name of the rack.","required":true}]}`,
	"type_overlay":        `{"type":"PhysicalServer","properties":[{"name":"org.management_department","value_type":"string","display_names":{"ko":"관리 부서"}}]}`,
}

// [REQ-1270] The schemas in the contract are what the Go types of the documents make: a field that is added to, or taken from, a type that a
// document is read into, a rule that names no field and a field with no sentence all fail here, until `praxium contract defschemas` is run.
func TestSchemasInTheContractAreWhatTheCodeMakes(t *testing.T) {
	res := defkinds.Schemas()
	if len(res.Missing) > 0 || len(res.Stale) > 0 {
		t.Fatalf("a field has no sentence: %v; a rule names no field: %v", res.Missing, res.Stale)
	}
	var doc struct {
		Components struct {
			Schemas map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(contract.OpenAPI(), &doc); err != nil {
		t.Fatal(err)
	}
	for name, want := range res.Schemas {
		var a, b any
		raw, _ := json.Marshal(want)
		_ = json.Unmarshal(raw, &a)
		b = doc.Components.Schemas[name]
		if !reflect.DeepEqual(a, b) {
			t.Errorf("the schema %s of the contract is not what the code makes of the type; run `go run ./cmd/praxium contract defschemas`, format the part with biome and assemble the contract", name)
		}
	}
	part, err := defkinds.Part()
	if err != nil || len(part) == 0 {
		t.Fatalf("the part of the contract: %v", err)
	}
}

// [REQ-1270] Every kind has a schema in the contract and a sample that fits it and that the check of the kind accepts.
func TestEveryKindHasASchemaAndASampleThatFitsIt(t *testing.T) {
	doc, err := contract.ParseDocument(contract.OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	v, err := contract.NewValidator(doc, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range defkinds.Kinds() {
		sample, ok := samples[k.Name]
		if !ok {
			t.Errorf("no sample for the kind %s", k.Name)
			continue
		}
		schema, ok := doc.Schema(k.Schema)
		if !ok {
			t.Errorf("%s: the contract has no schema %s", k.Name, k.Schema)
			continue
		}
		if _, ok := doc.Schema(k.ReadSchema); !ok {
			t.Errorf("%s: the contract has no schema %s", k.Name, k.ReadSchema)
		}
		if errs := v.ValidateJSON(map[string]any{"$ref": "#/components/schemas/" + k.Schema}, []byte(sample)); len(errs) > 0 {
			t.Errorf("%s: the sample does not fit %s: %v", k.Name, k.Schema, errs)
		}
		_ = schema
		if k.Name == model.OverlayKind {
			continue
		}
		if ps, _ := defkinds.Check(k.Name, []byte(sample)); len(ps) > 0 {
			t.Errorf("%s: the check refuses the sample: %+v", k.Name, ps)
		}
	}
}

// [REQ-1270] The saved query schema that was written by hand names the fields of the document the code reads, and no other.
func TestSavedQuerySchemaNamesTheFieldsOfTheDocument(t *testing.T) {
	doc, _ := contract.ParseDocument(contract.OpenAPI())
	schema, _ := doc.Schema("SavedQueryRequest")
	props := schema.(map[string]any)["properties"].(map[string]any)
	k, _ := defkinds.Lookup("saved_query")
	want := map[string]bool{"check_kg": true}
	for i := 0; i < k.Doc.NumField(); i++ {
		name, _, _ := strings.Cut(k.Doc.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			want[name] = true
		}
	}
	for name := range props {
		if !want[name] {
			t.Errorf("SavedQueryRequest has %s, which the document does not read", name)
		}
		delete(want, name)
	}
	for name := range want {
		t.Errorf("the document reads %s and SavedQueryRequest does not name it", name)
	}
}

// [REQ-1270] The values a schema limits a field to are the values the check accepts: each value of an enum is taken, and a value outside it is
// refused at that field.
func TestEnumsOfTheSchemaAreWhatTheChecksTake(t *testing.T) {
	doc, _ := contract.ParseDocument(contract.OpenAPI())
	cases := []struct {
		kind, schema string
		path         []string
	}{
		{"objective", "ObjectiveBody", []string{"severity"}}, {"objective", "ObjectiveBody", []string{"kind"}}, {"objective", "ObjectiveBody", []string{"target", "kind"}},
		{"alert_rule", "AlertRuleBody", []string{"severity"}}, {"alert_rule", "AlertRuleBody", []string{"kind"}}, {"alert_rule", "AlertRuleBody", []string{"min_state"}},
		{"alert_rule", "AlertRuleBody", []string{"match", "resource_kind"}},
	}
	for _, c := range cases {
		prop := enumOf(t, doc, c.schema, c.path)
		for _, val := range prop {
			body := sampleWith(t, samples[c.kind], c.path, val)
			for _, p := range problemsAt(c.kind, body, "/"+strings.Join(c.path, "/")) {
				// a value of one field may need another to fit (a kind and its target, a state and its kind): only a refusal of the value itself counts
				if strings.HasSuffix(p.Code, ".value") || strings.HasSuffix(p.Code, ".invalid") && !strings.Contains(p.Code, "min_state") && !strings.Contains(p.Code, "objective") && !strings.Contains(p.Code, "resource_id") {
					t.Errorf("%s %v=%v is in the enum and the check refuses it: %+v", c.kind, c.path, val, p)
				}
			}
		}
		bad := sampleWith(t, samples[c.kind], c.path, "not-in-the-list")
		if len(problemsAt(c.kind, bad, "/"+strings.Join(c.path, "/"))) == 0 {
			t.Errorf("%s %v: a value outside the enum is not refused at the field", c.kind, c.path)
		}
	}
}

func problemsAt(kind string, body []byte, pointer string) []defkinds.Problem {
	ps, _ := defkinds.Check(kind, body)
	var out []defkinds.Problem
	for _, p := range ps {
		if p.Pointer == pointer {
			out = append(out, p)
		}
	}
	return out
}

func enumOf(t *testing.T, doc *contract.Document, schema string, path []string) []any {
	t.Helper()
	cur, _ := doc.Schema(schema)
	for _, step := range path {
		obj := cur.(map[string]any)
		if ref, ok := obj["$ref"].(string); ok {
			obj = mustResolve(t, doc, ref)
		}
		next := obj["properties"].(map[string]any)[step]
		cur = next
	}
	obj := cur.(map[string]any)
	if ref, ok := obj["$ref"].(string); ok {
		obj = mustResolve(t, doc, ref)
	}
	list, ok := obj["enum"].([]any)
	if !ok {
		t.Fatalf("%s %v has no enum", schema, path)
	}
	return list
}

func mustResolve(t *testing.T, doc *contract.Document, ref string) map[string]any {
	t.Helper()
	v, err := doc.Resolve(ref)
	if err != nil {
		t.Fatal(err)
	}
	return v.(map[string]any)
}

func sampleWith(t *testing.T, sample string, path []string, value any) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(sample), &doc); err != nil {
		t.Fatal(err)
	}
	cur := doc
	for _, step := range path[:len(path)-1] {
		next, ok := cur[step].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[step] = next
		}
		cur = next
	}
	cur[path[len(path)-1]] = value
	out, _ := json.Marshal(doc)
	return out
}

// [REQ-1272] Every kind that has a check answers a mistake of a field with the pointer of the field, a code of its own family and the values
// its sentence is made of; a field that is not one of the document and a value of the wrong type are told as such.
func TestChecksTellTheFieldTheCodeAndTheValues(t *testing.T) {
	cases := []struct {
		kind, body, pointer, code string
	}{
		{"objective", `{"id":"o","target":{"kind":"feed","id":"f"},"kind":"freshness","threshold":{"within":"36h"},"severity":"loud"}`, "/severity", "objective.severity.value"},
		{"objective", `{"id":"o","target":{"kind":"feed","id":"f"},"kind":"fill_rate","threshold":{"min":0.9}}`, "/target/kind", "objective.target_kind.value"},
		{"objective", `{"id":"o","target":{"kind":"feed","id":"f"},"kind":"freshness","threshold":{"within":"36h"},"period":"5m"}`, "/period", "objective.period.range"},
		{"objective", `{"id":"o","target":{"kind":"feed","id":"f"},"kind":"freshness","threshold":{"within":"36h"},"sev":"x"}`, "", "objective.field.unknown"},
		{"objective", `{"id":"o","target":{"kind":"feed","id":3},"kind":"freshness","threshold":{"within":"36h"}}`, "/target/id", "objective.field.type"},
		{"alert_rule", `{"id":"Bad Id","kind":"run_failed"}`, "/id", "alert_rule.id.format"},
		{"alert_rule", `{"id":"r","kind":"anomaly"}`, "/kind", "alert_rule.kind.unavailable"},
		{"alert_rule", `{"id":"r","kind":"run_failed","match":{"resource_kind":"rack"}}`, "/match/resource_kind", "alert_rule.match.resource_kind.value"},
		{"edge_definition", `{"id":"e","title":"","description":"d","sql":"SELECT 1"}`, "/title", "saved_query.field.required"},
		{"edge_definition", `{"id":"e","title":"t","description":"d","sql":"DELETE FROM machine"}`, "/sql", "edge_definition.sql.refused"},
		{"saved_query", `{"id":"q","title":"t","description":"d","sql":"SELECT :a FROM machine"}`, "/sql", "saved_query.param.undeclared"},
		{"source", `{"id":"s","adapter":"ftp","datasets":[]}`, "/adapter", ""},
		{"mapping", `{"feeds":[],"colour":"red"}`, "/colour", "definition.unknown_field"},
	}
	for _, c := range cases {
		ps, ok := defkinds.Check(c.kind, []byte(c.body))
		if !ok {
			t.Fatalf("%s: no check", c.kind)
		}
		var found *defkinds.Problem
		for i, p := range ps {
			if p.Pointer == c.pointer && (c.code == "" || p.Code == c.code) {
				found = &ps[i]
			}
		}
		if found == nil {
			t.Errorf("%s %s: no problem at %q with code %q: %+v", c.kind, c.body, c.pointer, c.code, ps)
			continue
		}
		if found.Code == "" || found.Message == "" || found.Params == nil {
			t.Errorf("%s: a problem lacks its code, its sentence or its params: %+v", c.kind, found)
		}
	}
}

// [REQ-1272] A document whose id is not the name of its item is a problem at /id.
func TestTheIdOfADocumentIsTheNameOfItsItem(t *testing.T) {
	ps, _ := defkinds.CheckItem("objective", "other", []byte(samples["objective"]))
	if len(ps) != 1 || ps[0].Pointer != "/id" || ps[0].Code != "objective.id.name_mismatch" {
		t.Fatalf("problems = %+v", ps)
	}
	if ps, _ := defkinds.CheckItem("objective", "fresh-servers", []byte(samples["objective"])); len(ps) != 0 {
		t.Fatalf("problems = %+v", ps)
	}
}

// [REQ-1274] An overlay a person writes is judged against the standard model and a problem of one property is at that property.
func TestOverlayProblemsAreAtTheProperty(t *testing.T) {
	base, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	if ps := defkinds.OverlayProblems(base, []byte(samples["type_overlay"])); len(ps) != 0 {
		t.Fatalf("a good overlay is refused: %+v", ps)
	}
	bad := `{"type":"PhysicalServer","properties":[{"name":"org.ok","value_type":"string"},{"name":"BadName","value_type":"string"}]}`
	ps := defkinds.OverlayProblems(base, []byte(bad))
	if len(ps) == 0 {
		t.Fatal("a property with a bad name is accepted")
	}
	if !bytes.Contains([]byte(ps[0].Pointer), []byte("/properties/1")) {
		t.Errorf("the problem is at %q, not at the property", ps[0].Pointer)
	}
	if ps := defkinds.OverlayProblems(base, []byte(`{"type":"NoSuchType","properties":[]}`)); len(ps) == 0 {
		t.Error("a target that is not in the model is accepted")
	}
}

// [REQ-1270] The lists a screen chooses from are the lists the checks use.
func TestCatalogListsAreTheListsOfTheChecks(t *testing.T) {
	for _, e := range ingest.OpCatalog() {
		reads, required, ok := ingest.OpFields(e.ID)
		if !ok || len(reads) == 0 && e.ID != ingest.OpSelectRename {
			t.Errorf("%s: no fields", e.ID)
		}
		for _, r := range required {
			found := false
			for _, f := range reads {
				found = found || f == r
			}
			if !found {
				t.Errorf("%s requires %s and does not read it", e.ID, r)
			}
		}
	}
	if len(ingest.OpCatalog()) != len(ingest.SupportedOps) {
		t.Error("an operation of the build is not in the catalog")
	}
}
