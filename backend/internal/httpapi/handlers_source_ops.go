package httpapi

import (
	"encoding/json"
	"errors"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The routes that reach a source for a person (REQ-491, REQ-495): the check and the introspection of a stored source, and of a definition
// that is not stored. A stored source is judged by inspect_sources. A definition that is not stored may name any address and any secret,
// so it needs edit_definitions and run_sources both (the same two a change of a connection needs, REQ-439). Every connection is a line of
// the audit log that names who, which source, which address and why, and never a value (REQ-497).

// inspectors are the roles of the ability inspect_sources.
var inspectors = []string{string(access.RoleEditor), string(access.RoleOperator), string(access.RoleAdmin)}

func sourceOpRoutes() []routeSpec {
	return []routeSpec{
		{method: "POST", path: "/v1/sources/{source_id}:check", roles: inspectors, handle: (*call).checkStoredSource, mux: "/v1/sources/{source_action}"},
		{method: "POST", path: "/v1/sources/{source_id}:introspect", roles: inspectors, handle: (*call).introspectStoredSource, mux: "/v1/sources/{source_action}"},
		post("/v1/sources:check", inspectors, (*call).uncheckedSourceCheck),
		post("/v1/sources:introspect", inspectors, (*call).uncheckedSourceIntrospect),
	}
}

// sourceOpsService is the service that reaches the sources, or the answer of a server that has none.
func (c *call) sourceOpsService() (SourceOps, bool) {
	if c.s.sourceOps == nil {
		c.fail("server.ingest_disabled", nil)
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.sourceOps, true
}

// sourceOpBody is the body of the four routes. Source is the definition that is not stored (only the routes of that kind take it).
type sourceOpBody struct {
	Source    json.RawMessage `json:"source"`
	DatasetID string          `json:"dataset_id"`
	MaxRows   int             `json:"max_rows"`
}

// storedSourceBody reads the body of a check or an introspection of a stored source, and the id the verb of the path names.
func (c *call) storedSourceBody(verb string) (id string, body sourceOpBody, ok bool) {
	if id, ok = c.actionID("source_action", verb); !ok {
		return "", body, false
	}
	if !c.readBody(&body) || len(body.Source) > 0 && c.refuseSourceField() {
		return "", body, false
	}
	return id, body, true
}

func (c *call) checkStoredSource() {
	if id, body, ok := c.storedSourceBody("check"); ok {
		c.runSourceCheck(SourceOpInput{SourceID: id, DatasetID: body.DatasetID, Actor: c.subject.ID}, true)
	}
}

func (c *call) introspectStoredSource() {
	if id, body, ok := c.storedSourceBody("introspect"); ok {
		if in, ok := c.introspectInput(SourceOpInput{SourceID: id, DatasetID: body.DatasetID, Actor: c.subject.ID}, body); ok {
			c.runSourceIntrospect(in)
		}
	}
}

func (c *call) refuseSourceField() bool {
	c.fail("invalid_input.field", map[string]any{"reason": "unknown_field"}, field("/source", "invalid_input.field", map[string]any{"reason": "unknown_field"}))
	return true
}

// introspectInput checks max_rows of a body and puts it in the input.
func (c *call) introspectInput(in SourceOpInput, body sourceOpBody) (SourceOpInput, bool) {
	if body.MaxRows < 0 || body.MaxRows > ingestsvc.MaxPreviewRows {
		c.fail("invalid_input.field", nil, field("/max_rows", "invalid_input.field_format", map[string]any{"expected": "a number from 1 to 1000"}))
		return in, false
	}
	in.MaxRows = body.MaxRows
	return in, true
}

// unsavedInput reads the body of a call about a definition that is not stored and judges the caller: both abilities are needed.
func (c *call) unsavedInput() (SourceOpInput, sourceOpBody, bool) {
	var body sourceOpBody
	if !c.readBody(&body) {
		return SourceOpInput{}, body, false
	}
	if len(body.Source) == 0 {
		c.fail("invalid_input.field_required", map[string]any{"field": "source"}, field("/source", "invalid_input.field_required", map[string]any{}))
		return SourceOpInput{}, body, false
	}
	target := access.Target{Kind: "source"}
	for _, ability := range []access.Ability{access.AbilityEditDefinitions, access.AbilityRunSources} {
		if !c.s.authz.Decide(c.subject, ability, target).Allowed {
			c.fail("permission.role_missing", map[string]any{"required": rolesOf(ability), "ability": string(ability)})
			return SourceOpInput{}, body, false
		}
	}
	return SourceOpInput{Document: body.Source, DatasetID: body.DatasetID, Actor: c.subject.ID}, body, true
}

func rolesOf(a access.Ability) []string {
	var out []string
	for _, r := range access.RolesFor(a) {
		out = append(out, string(r))
	}
	return out
}

func (c *call) uncheckedSourceCheck() {
	if _, ok := c.sourceOpsService(); !ok {
		return
	}
	in, _, ok := c.unsavedInput()
	if ok {
		c.runSourceCheck(in, false)
	}
}

func (c *call) uncheckedSourceIntrospect() {
	if _, ok := c.sourceOpsService(); !ok {
		return
	}
	in, body, ok := c.unsavedInput()
	if !ok {
		return
	}
	if in, ok = c.introspectInput(in, body); ok {
		c.runSourceIntrospect(in)
	}
}

// sourceOpError answers a refusal of the service of the connections: a definition that is wrong is told at its place, anything else as
// the routes of the runs tell it.
func (c *call) sourceOpError(err error, in SourceOpInput) {
	var invalid *ItemsInvalid
	if errors.As(err, &invalid) {
		c.itemsError(err)
		return
	}
	c.ingestError(err, ingestRef{source: in.SourceID})
}

func (c *call) runSourceCheck(in SourceOpInput, stored bool) {
	svc, ok := c.sourceOpsService()
	if !ok {
		return
	}
	res, err := svc.Check(c.r.Context(), in)
	if err != nil {
		c.sourceOpError(err, in)
		return
	}
	allOK := true
	datasets := make([]map[string]any, 0, len(res.Datasets))
	for _, d := range res.Datasets {
		allOK = allOK && d.Result.Kind == ingestsvc.CheckOK
		datasets = append(datasets, checkView(d))
	}
	c.auditConnection("source_checked", "check", res.Target, "ok", allOK, "datasets", len(res.Datasets))
	c.ok(map[string]any{"source_id": res.Target.SourceID, "adapter": res.Target.Adapter, "stored": res.Target.Stored, "ok": allOK, "datasets": datasets}, nil)
}

// auditConnection writes the line of a connection to a source: who asked, which source, to which address and for what (REQ-497).
func (c *call) auditConnection(event, purpose string, t SourceTarget, attrs ...any) {
	base := []any{"source_id", t.SourceID, "adapter", t.Adapter, "host", t.Host, "port", t.Port, "stored", t.Stored, "purpose", purpose}
	c.audit(event, append(base, attrs...)...)
}

func checkView(d DatasetCheck) map[string]any {
	steps := make([]map[string]any, 0, len(d.Result.Steps))
	for _, s := range d.Result.Steps {
		steps = append(steps, map[string]any{"name": s.Name, "kind": string(s.Kind), "message": s.Message})
	}
	notes := make([]map[string]any, 0, len(d.Result.Notes))
	for _, n := range d.Result.Notes {
		notes = append(notes, map[string]any{"code": n.Code, "message": n.Message})
	}
	var cert any
	if k := d.Result.Cert; k != nil {
		cert = map[string]any{"subject": k.Subject, "issuer": k.Issuer, "sans": nonNilStrings(k.SANs), "sans_more": k.SANsMore, "not_before": timeText(k.NotBefore),
			"not_after": timeText(k.NotAfter), "spki_sha256": k.SPKISHA256, "truncated": k.Truncated}
	}
	return map[string]any{"dataset": d.Dataset, "kind": string(d.Result.Kind), "message": d.Result.Message, "rows": d.Result.Rows, "steps": steps, "notes": notes, "certificate": cert}
}

func (c *call) runSourceIntrospect(in SourceOpInput) {
	svc, ok := c.sourceOpsService()
	if !ok {
		return
	}
	res, err := svc.Introspect(c.r.Context(), in)
	if err != nil {
		c.sourceOpError(err, in)
		return
	}
	kept := map[string][]json.RawMessage{}
	datasets := make([]map[string]any, 0, len(res.Datasets))
	for _, d := range res.Datasets {
		rows := make([]map[string]string, 0, len(d.Rows))
		for _, r := range d.Rows {
			rows = append(rows, r)
			raw, _ := json.Marshal(r)
			kept[d.Dataset] = append(kept[d.Dataset], raw)
		}
		datasets = append(datasets, map[string]any{"dataset": d.Dataset, "capabilities": nonNilStrings(d.Capabilities), "kind": string(d.Kind), "message": d.Message,
			"columns": nonNilStrings(d.Columns), "rows": rows, "masked": d.Masked, "note": textOrNil(d.Note), "stats": nonNilStats(d.Stats), "key_candidates": nonNilStrings(d.KeyCandidates)})
	}
	handle, ends := c.s.samples.put(c.subject.ID, res.Target.SourceID, kept)
	tables := make([]map[string]any, 0, len(res.Tables))
	for _, t := range res.Tables {
		cols := make([]map[string]any, 0, len(t.Columns))
		for _, col := range t.Columns {
			cols = append(cols, map[string]any{"name": col.Name, "type": col.Type, "nullable": col.Nullable})
		}
		tables = append(tables, map[string]any{"schema": t.Schema, "name": t.Name, "columns": cols, "primary_key": nonNilStrings(t.PrimaryKey)})
	}
	c.auditConnection("source_introspected", "introspect", res.Target, "datasets", len(res.Datasets), "tables", len(res.Tables))
	c.ok(map[string]any{"source_id": res.Target.SourceID, "adapter": res.Target.Adapter, "stored": res.Target.Stored, "handle": handle, "expires_at": timeText(ends),
		"datasets": datasets, "tables": tables}, nil)
}

// handleSamples gives the rows a handle of the caller's holds. It is the caller's own: the right to inspect sources is needed and no one
// else's handle is found.
func (c *call) handleSamples(handle string) (map[string][]json.RawMessage, bool) {
	if !c.s.authz.Decide(c.subject, access.AbilityInspectSources, access.Target{Kind: "source"}).Allowed {
		c.fail("permission.role_missing", map[string]any{"required": rolesOf(access.AbilityInspectSources), "ability": string(access.AbilityInspectSources)})
		return nil, false
	}
	rows, ok := c.s.samples.take(c.subject.ID, handle)
	if !ok {
		c.notFound("sample", handle)
	}
	return rows, ok
}

// nonNilStats is the statistics of a sample as a list that is never null.
func nonNilStats(l []ingestsvc.ColumnStat) []ingestsvc.ColumnStat {
	if l == nil {
		return []ingestsvc.ColumnStat{}
	}
	return l
}
