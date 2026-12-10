package pgstorerig

import (
	"context"
	"database/sql"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// qscWorld is a KG with a small model of two types (a machine and a server below it), two objects, the head, and one object of a
// large apply that is not readable yet.
type QscWorld struct {
	St     *pgstore.Store
	Admin  *sql.DB
	No     int64
	Token  string
	Schema string
}

// qscModel is the model: a machine (no 1) with a serial (open), a number of cpus (restricted), a boot password (confidential), a
// temperature (volatile, open) and a coolant level (volatile, confidential), and a server (no 2) below it with a bay (open).
func QscModel(t TB) pgstore.SchemaModel { return QscModelNamed(t, "serial") }

// qscModelNamed is the model with the serial of the machine under another name and the properties that are given added to the machine.
func QscModelNamed(t TB, serialName string, extra ...model.Property) pgstore.SchemaModel {
	t.Helper()
	common := model.Trait{
		ID: SxID[model.TraitKind](t, "tr.common"), Name: "Common",
		Properties: []model.Property{
			SxProp(t, "pr.common.name", "name", 1, "vt.string", model.ChangeSlow),
			SxProp(t, "pr.common.life", "life", 4, "vt.string", model.ChangeDynamic),
		},
	}
	serial := SxProp(t, "pr.machine.serial", serialName, 10, "vt.string", model.ChangeStatic)
	cpus := SxProp(t, "pr.machine.cpus", "cpus", 11, "vt.integer", model.ChangeSlow)
	cpus.Sensitivity = model.SensitivityRestricted
	boot := SxProp(t, "pr.machine.boot", "boot", 12, "vt.string", model.ChangeSlow)
	boot.Sensitivity = model.SensitivityConfidential
	temp := SxProp(t, "pr.machine.temp", "temp", 13, "vt.number", model.ChangeDynamic)
	coolant := SxProp(t, "pr.machine.coolant", "coolant", 14, "vt.number", model.ChangeDynamic)
	coolant.Sensitivity = model.SensitivityConfidential
	owner := SxProp(t, "pr.machine.rack_owner", "org.rack_owner", model.OrgNumberBase, "vt.string", model.ChangeSlow)
	owner.Namespace, owner.Sensitivity = model.NamespaceOrg, model.SensitivityRestricted
	extra = append([]model.Property{owner}, extra...)
	machine := SxType(t, "ot.machine", 1, "Machine", append([]model.Property{serial, cpus, boot, temp, coolant}, extra...)...)
	server := SxType(t, "ot.server", 2, "Server", SxProp(t, "pr.server.bay", "bay", 20, "vt.string", model.ChangeSlow),
		SxProp(t, "pr.server.fan", "fan", 21, "vt.integer", model.ChangeDynamic))
	server.Parent, server.Traits = machine.ID, nil
	reg, err := model.NewRegistry(model.Definitions{ModelVersion: 1, Traits: []model.Trait{common}, ObjectTypes: []model.ObjectType{machine, server}})
	if err != nil {
		t.Fatal(err)
	}
	return pgstore.SchemaModel{Registry: reg, Search: pgschema.NewSearchSet(), WithStats: true}
}

func (w *QscWorld) Role(grade model.Sensitivity) string {
	return pgschema.QuoteIdent(pgschema.QueryRoleName(w.Token, w.No, grade))
}

// as runs fn in a transaction as the role of a grade, with the search path of the grade; the transaction is rolled back.
func (w *QscWorld) As(t TB, grade model.Sensitivity, watermark bool, fn func(tx *sql.Tx)) {
	t.Helper()
	tx, err := w.Admin.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{"SET LOCAL ROLE " + w.Role(grade), "SET LOCAL search_path = " + pgschema.SearchPath(w.No, grade, watermark)} {
		if _, err := tx.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	fn(tx)
}

// qscStrings reads the first column of a query as texts.
func QscStrings(t TB, tx *sql.Tx, query string, args ...any) []string {
	t.Helper()
	rows, err := tx.Query(query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s sql.NullString
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s.String)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
