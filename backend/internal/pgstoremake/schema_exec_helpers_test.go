package pgstoremake

import (
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"testing"
)

func sxTables(t *testing.T, admin *sql.DB, schema string) int {
	return pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_tables WHERE schemaname = $1`, schema)
}

func sxInvalid(t *testing.T, admin *sql.DB, schema string) int {
	return pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND NOT i.indisvalid`, schema)
}

// sxSmall is a model of two types (a server with a key, a number, a time, a list and a volatile value, and a
// rack), changed by the words: "type" adds a third type, "serverstate" adds a volatile attribute to the server
// (a column to add), "rackstate" adds one to the rack (a table to make), "kind" changes the value kind of an
// attribute and "notype" takes the rack away.
func sxSmall(t *testing.T, search []pgschema.SearchEntry, words ...string) pgstore.SchemaModel {
	t.Helper()
	has := map[string]bool{}
	for _, w := range words {
		has[w] = true
	}
	common := model.Trait{
		ID: pgstorerig.SxID[model.TraitKind](t, "tr.common"), Name: "Common",
		Properties: []model.Property{
			pgstorerig.SxProp(t, "pr.common.name", "name", 1, "vt.string", model.ChangeSlow),
			pgstorerig.SxProp(t, "pr.common.life", "life", 4, "vt.string", model.ChangeDynamic),
			pgstorerig.SxProp(t, "pr.common.oper", "oper", 7, "vt.string", model.ChangeDynamic),
		},
	}
	cpuKind := "vt.integer"
	if has["kind"] {
		cpuKind = "vt.string"
	}
	serverProps := []model.Property{
		pgstorerig.SxProp(t, "pr.server.serial", "serial", 10, "vt.string", model.ChangeStatic),
		pgstorerig.SxProp(t, "pr.server.cpus", "cpus", 11, cpuKind, model.ChangeSlow),
		pgstorerig.SxProp(t, "pr.server.booted", "booted", 12, "vt.time", model.ChangeSlow),
		pgstorerig.SxProp(t, "pr.server.temp", "temp", 13, "vt.number", model.ChangeDynamic),
		pgstorerig.SxProp(t, "pr.server.tags", "tags", 14, "vt.list", model.ChangeSlow),
	}
	if has["serverstate"] {
		serverProps = append(serverProps, pgstorerig.SxProp(t, "pr.server.fan", "fan", 15, "vt.number", model.ChangeDynamic))
	}
	server := pgstorerig.SxType(t, "ot.server", 1, "Server", serverProps...)
	units := pgstorerig.SxProp(t, "pr.rack.units", "units", 20, "vt.quantity", model.ChangeSlow)
	units.Unit = "u"
	rackProps := []model.Property{units}
	if has["rackstate"] {
		rackProps = append(rackProps, pgstorerig.SxProp(t, "pr.rack.load", "load", 21, "vt.number", model.ChangeDynamic))
	}
	types := []model.ObjectType{server}
	if !has["notype"] {
		types = append(types, pgstorerig.SxType(t, "ot.rack", 2, "Rack", rackProps...))
	}
	if has["type"] {
		types = append(types, pgstorerig.SxType(t, "ot.pdu", 3, "Pdu", pgstorerig.SxProp(t, "pr.pdu.model", "model", 30, "vt.string", model.ChangeStatic)))
	}
	reg, err := model.NewRegistry(model.Definitions{ModelVersion: 1, Traits: []model.Trait{common}, ObjectTypes: types})
	if err != nil {
		t.Fatal(err)
	}
	return pgstore.SchemaModel{Registry: reg, Search: pgschema.NewSearchSet(search...), WithStats: true}
}

func sxSearch(pairs ...int) []pgschema.SearchEntry {
	var out []pgschema.SearchEntry
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, pgschema.SearchEntry{TypeNo: pairs[i], AttrNo: pairs[i+1]})
	}
	return out
}

// sxRow puts one object into the table of a type, with the document as given.
func sxRow(t *testing.T, admin *sql.DB, schema, table string, no int, doc string) {
	t.Helper()
	pgstorerig.SxRun(t, admin, fmt.Sprintf(`INSERT INTO %s (obj_no, ref, name, min_grade, doc, content_hash, row_hash, seq_from)
		VALUES ($1::bigint, 'ref-'||$1::bigint::text, 'n', 0, $2::jsonb, '\x00', '\x00', 1)`, pgschema.Qualified(schema, table)), no, doc)
}
