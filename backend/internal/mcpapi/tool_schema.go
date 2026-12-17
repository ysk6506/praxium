package mcpapi

import (
	"context"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// kg_schema: the description of the model in pieces that fit a model's context (REQ-596). It reads the model the server holds, which no KG
// changes; the text of the model (names and descriptions) is in data and nowhere else (REQ-510).

const schemaDescription = "Describe the model: list object types, link types and identifier schemes, search them by a word, or read one by its exact name."

const schemaInput = `{"type":"object","properties":{` +
	`"kg":{"type":"string","description":"Name or id of the KG. Default main."},` +
	`"detail":{"type":"string","enum":["brief","full"],"description":"brief gives names only; full adds descriptions."},` +
	`"name":{"type":"string","description":"A word to search for, or the exact name of an object type, link type or identifier scheme to read in full."}` +
	`},"additionalProperties":false}`

const schemaEntrySchema = `{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"parent":{"type":"string"},"layer":{"type":"string"},"description":{"type":"string"}},"required":["name"]}}`

const schemaDataSchema = `{"type":"object","properties":{"object_types":` + schemaEntrySchema + `,"link_types":` + schemaEntrySchema + `,"identifier_schemes":` + schemaEntrySchema + `,` +
	`"detail":{"type":["object","null"],"properties":{"kind":{"type":"string"},"name":{"type":"string"},"description":{"type":"string"},"parent":{"type":["string","null"]},"layer":{"type":["string","null"]},` +
	`"traits":{"type":"array","items":{"type":"string"}},"properties":{"type":"array","items":{"type":"object"}},"link_rules":{"type":"array","items":{"type":"object"}},"hidden_properties":{"type":"integer"}}}},` +
	`"required":["object_types","link_types","identifier_schemes","detail"]}`

const schemaMetaSchema = `{"type":"object","properties":{"kg":{"type":"string"},"kg_alias":{"type":["string","null"]},"model_version":{"type":"string"},"model_hash":{"type":"string"},"result_complete":{"type":"boolean"},` +
	`"truncated":{"type":"boolean"},"returned":{"type":"integer"},"values_truncated":{"type":"boolean"}},` +
	`"required":["kg","kg_alias","model_version","model_hash","result_complete","truncated","returned","values_truncated"],"additionalProperties":false}`

type schemaMeta struct {
	kgName
	ModelVersion    string `json:"model_version"`
	ModelHash       string `json:"model_hash"`
	ResultComplete  bool   `json:"result_complete"`
	Truncated       bool   `json:"truncated"`
	Returned        int    `json:"returned"`
	ValuesTruncated bool   `json:"values_truncated"`
}

const (
	schemaNextList   = "To read one name in full, call this tool again with name set to its exact name. A word in name searches the names and the descriptions."
	schemaNextDetail = "The rules of the links show which link type joins which two types and the direction of the join: the example is the join to write in SQL."
	schemaNextCut    = "The descriptions were left out because the list is too long. Call this tool again with name set to a word to get them for fewer entries."
)

// SchemaTool is kg_schema.
func SchemaTool(deps ToolDeps) Tool {
	return Tool{Name: "kg_schema", Description: schemaDescription, Kind: KindKGRead, Input: json.RawMessage(schemaInput),
		Output: json.RawMessage(`{"type":"object","properties":{"meta":` + schemaMetaSchema + `,"next":{"type":"string"},"data":` + schemaDataSchema + `},"required":["meta","next","data"],"additionalProperties":false}`),
		Run:    func(ctx context.Context, c Call) Result { return runSchema(ctx, deps, c) }}
}

func runSchema(ctx context.Context, deps ToolDeps, c Call) Result {
	obj, p := argsOf(c.Args, "name")
	if p != nil {
		return Result{Problem: p}
	}
	kg, full, p := kgAndDetail(obj)
	if p != nil {
		return Result{Problem: p}
	}
	svc, p := deps.service()
	if p != nil {
		return Result{Problem: p}
	}
	name := stringArg(obj, "name")
	read := ReadNote{KG: kg}
	// the attributes the tool names are those the caller reads in the KG, under the cap of the interface (ADR-0213)
	scope, p := svc.ObserveScope(ctx, kgread.Request{Subject: c.Subject, KG: kg, Agent: true})
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	data := svc.Schema(scope, kgread.SchemaInput{Name: name, Full: full})
	next := schemaNextList
	cut := false
	if full && sizeOf(data) > deps.maxBytes() {
		data, next, cut = svc.Schema(scope, kgread.SchemaInput{Name: name}), schemaNextCut, true
	}
	if data.Detail != nil {
		next = schemaNextDetail
	}
	safe, valuesCut, err := safeData(data)
	if err != nil {
		return Result{Problem: &kgread.Problem{Code: "server.internal"}, Read: read}
	}
	info := deps.info()
	count := len(data.ObjectTypes) + len(data.LinkTypes) + len(data.IdentifierSchemes)
	read.Count, read.Truncated = count, cut
	return Result{Structured: envelope{
		Meta: schemaMeta{kgName: deps.kgName(ctx, kg), ModelVersion: info.ModelVersion, ModelHash: info.ModelHash, ResultComplete: !cut, Truncated: cut, Returned: count, ValuesTruncated: valuesCut},
		Next: next, Data: safe}, Read: read}
}

// info is what the server tells of itself at the moment of a call.
func (d ToolDeps) info() Info {
	if d.InfoNow != nil {
		return d.InfoNow()
	}
	return d.Info
}
