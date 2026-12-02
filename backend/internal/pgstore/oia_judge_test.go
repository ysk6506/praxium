package pgstore

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The tests of the judgements that open a KG as pure functions (ADR-0149): no database.

// The order of a server against a KG (ADR-0142 decision 12): the same model is the same; otherwise the number of the set; with the
// same number, a model the shape lacks something of is ahead, and one the shape holds is ahead only when the shape was last brought
// to it. The judgement of a write gives the reason of each, and a read is refused only for a conflict or another generator.
//
// [REQ-791] [REQ-792]
func TestOiaTheOrderOfAServerAgainstAKGAndTheReasonsOfTheJudgements(t *testing.T) {
	std := sxStandard(t, true)
	org := pxtOrgModelOn(t, std)
	stdHash, orgHash := std.Registry.Hash(), org.Registry.Hash()
	shapeOrg := oiaManifestOf(t, org)
	shapeStd := oiaManifestOf(t, std)
	apart := oiaManifestOf(t, std)
	apart.Types[0].Docs = append(apart.Types[0].Docs, pgschema.Column{AttrNo: model.OrgNumberBase + 900, Kind: model.BaseString})
	at := func(no int64, m kernel.Hash) graph.DefinitionEvent {
		return graph.DefinitionEvent{Ordinal: 1, SetNo: no, ModelHash: m}
	}
	numbered := func(m SchemaModel, no int64) SchemaModel { m.DefinitionSetNo = no; return m }
	for _, c := range []struct {
		name       string
		kg         graph.DefinitionEvent
		server     SchemaModel
		shape      pgschema.Manifest
		shapeModel kernel.Hash
		order      order
		write      string
	}{
		{"the same model", at(0, stdHash), std, shapeStd, stdHash, orderSame, ""},
		{"a newer set", at(1, orgHash), numbered(std, 2), shapeOrg, orgHash, orderAhead, ReasonFollowPending},
		{"an older set", at(2, stdHash), numbered(org, 1), shapeOrg, orgHash, orderBehind, ReasonServerBehind},
		{"the same set, a model with more than the shape", at(0, stdHash), org, shapeStd, stdHash, orderAhead, ReasonFollowPending},
		{"the same set, each has what the other lacks", at(0, stdHash), org, apart, stdHash, orderAhead, ReasonFollowPending},
		{"the same set, the model the shape was brought to", at(0, stdHash), org, shapeOrg, orgHash, orderAhead, ReasonFollowPending},
		{"the same set, a model the shape holds and was not brought to", at(0, orgHash), std, shapeOrg, orgHash, orderBehind, ReasonServerBehind},
	} {
		rel, err := pgschema.Relate(c.shape, oiaManifestOf(t, c.server))
		noErr(t, c.name, err)
		if got := orderOf(c.kg, c.server, rel, c.shapeModel.String()); got != c.order {
			t.Errorf("%s: the order %d, want %d", c.name, got, c.order)
		}
		rec := SchemaRecord{KG: sxKG(t, 1), KGNo: 1, GeneratorVersion: pgschema.GeneratorVersion, RegistryHash: c.shapeModel.String(), Manifest: c.shape}
		if err := CheckSchemaRead(rec, c.server); err != nil {
			t.Errorf("%s: a read is refused: %v", c.name, err)
		}
		if got := MismatchReason(CheckSchemaWrite(rec, c.server, c.kg)); got != c.write {
			t.Errorf("%s: a write gives the reason %q, want %q", c.name, got, c.write)
		}
	}
	if err := CheckSchemaWrite(SchemaRecord{KGNo: 1, GeneratorVersion: pgschema.GeneratorVersion, Manifest: shapeStd}, SchemaModel{}, at(0, stdHash)); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a model without a registry: %v", err)
	}
	if MismatchReason(kernel.Errorf(CodeSchemaMismatch, "x")) != "" || MismatchReason(nil) != "" {
		t.Error("a refusal without a reason has one")
	}
	made := writingOf(graph.DefinitionEvent{}, false, org.definitionSet(), org)
	if made.ModelHash != orgHash || made.SetNo != 0 {
		t.Errorf("what a KG made from the model of its set writes with: %+v", made)
	}
	if other := writingOf(graph.DefinitionEvent{}, false, kernel.HashBytes([]byte("oia")), org); other.ModelHash != kernel.HashBytes([]byte("oia")) {
		t.Errorf("what a KG made from another set writes with: %+v", other)
	}
}

// What the start says of each end of an adjustment or an extension: adjusted, left for the reason (not an addition, another run,
// a server behind, a KG closed for now), or a failure that is passed on. A model whose plan cannot be made is refused for both a
// read and a write; a refusal tells its message without its code.
//
// [REQ-685] [REQ-791]
func TestOiaTheStartSaysWhyItLeftAKGAndAModelWithoutAPlanIsRefused(t *testing.T) {
	kg := sxKG(t, 1)
	for _, c := range []struct {
		err    error
		left   string
		failed bool
	}{
		{nil, "", false},
		{kernel.Errorf(pgschema.CodeNotAdditive, "x"), "not an addition", false},
		{kernel.Errorf(kernel.CodeConflict, "x"), "another run", false},
		{mismatch(ReasonServerBehind, "x; y"), ReasonServerBehind, false},
		{kernel.Errorf(CodeKGRestoring, "x"), "closed for now", false},
		{kernel.Errorf(graph.CodeKGNotFound, "x"), "closed for now", false},
		{kernel.Errorf(kernel.CodeInternal, "x"), "", true},
	} {
		got, err := startupOf(kg, c.err)
		switch {
		case c.failed:
			if err == nil || got != nil {
				t.Errorf("%v: a failure is not passed on: %+v, %v", c.err, got, err)
			}
		case c.err == nil:
			if err != nil || got == nil || !got.Adjusted || got.KG != kg {
				t.Errorf("an adjustment that ended: %+v, %v", got, err)
			}
		default:
			if err != nil || got == nil || got.Adjusted || !strings.Contains(got.Reason, c.left) {
				t.Errorf("%v: %+v, %v", c.err, got, err)
			}
		}
	}
	rec := SchemaRecord{KG: kg, KGNo: 1, GeneratorVersion: pgschema.GeneratorVersion, Manifest: oiaManifestOf(t, sxStandard(t, true))}
	if err := CheckSchemaRead(rec, SchemaModel{}); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a read with a model without a registry: %v", err)
	}
	a := &kgAccess{id: kg, rec: rec}
	a.judge()
	if kernel.CodeOf(a.readErr) != kernel.CodeInvalidValue || kernel.CodeOf(a.writeErr) != kernel.CodeInvalidValue {
		t.Errorf("an access with a model without a registry: %v, %v", a.readErr, a.writeErr)
	}
	if plainOf(kernel.Errorf(CodeSchemaMismatch, "the text")) != "the text" || plainOf(sql.ErrNoRows) != sql.ErrNoRows.Error() {
		t.Error("the message of a refusal is not its text alone")
	}
}
