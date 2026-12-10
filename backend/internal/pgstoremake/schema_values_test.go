package pgstoremake

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"strconv"
	"strings"
	"testing"
)

// svmAttr is a volatile attribute of the manifest: where it is and of which kind.
type svmAttr struct {
	table  string
	typeNo int
	attrNo int
	kind   model.BaseKind
	common bool
}

// svmFind finds the first volatile attribute of each kind in the manifest of the KG, the common ones first.
func svmFind(rec pgstore.SchemaRecord) map[model.BaseKind]svmAttr {
	out := map[model.BaseKind]svmAttr{}
	for _, c := range rec.Manifest.CommonState {
		if _, ok := out[c.Kind]; !ok {
			out[c.Kind] = svmAttr{pgschema.TableObjectState, 0, c.AttrNo, c.Kind, true}
		}
	}
	for _, ty := range rec.Manifest.Types {
		for _, c := range ty.State {
			if _, ok := out[c.Kind]; !ok {
				out[c.Kind] = svmAttr{pgschema.StateTable(ty.TypeNo), ty.TypeNo, c.AttrNo, c.Kind, false}
			}
		}
	}
	return out
}

// svmOldRow writes a row of values as the generator before kept it: the value in prov, the columns empty.
func svmOldRow(t *testing.T, admin *sql.DB, schema string, a svmAttr, objNo int, entry string) {
	t.Helper()
	table := pgschema.Qualified(schema, a.table)
	prov := fmt.Sprintf(`{"%d":%s}`, a.attrNo, entry)
	if a.common {
		pgstorerig.SxRun(t, admin, `INSERT INTO `+table+` (obj_no, type_no, prov) VALUES ($1, 1, $2)`, objNo, prov)
		return
	}
	pgstorerig.SxRun(t, admin, `INSERT INTO `+table+` (obj_no, prov) VALUES ($1, $2)`, objNo, prov)
}

// [REQ-763]
func TestSvmAnIndexThatAnAdjustmentLeftInvalidIsBuiltAgainByTheNextRun(t *testing.T) {
	ctx := context.Background()
	st, admin := pgstorerig.IgtOpenStandard(t)
	kg, schema := pgstorerig.SsuOldKG(t, st, admin, 72)
	rec, err := st.StorageSchema(ctx, kg)
	pgstorerig.NoErr(t, "record", err)
	ty := rec.Manifest.Types[0].TypeNo
	fold := pgschema.Qualified(schema, pgschema.NameIndexFold(ty))
	pgstorerig.SxRun(t, admin, `UPDATE pg_index SET indisvalid = false WHERE indexrelid = '`+fold+`'::regclass`)
	pgstorerig.SxRun(t, admin, `DROP INDEX `+pgschema.Qualified(schema, pgschema.NameIndex(ty)))
	pgstorerig.SxRun(t, admin, `UPDATE kg_schema_state SET state = 'index_pending' WHERE kg_id = $1`, kg.String())
	if _, err := st.AdjustStorageSchema(ctx, kg, pgstorerig.SxStandard(t, true)); err != nil {
		t.Fatal(err)
	}
	if n := sxInvalid(t, admin, schema); n != 0 {
		t.Errorf("%d indexes are still invalid", n)
	}
	for _, name := range []string{pgschema.NameIndex(ty), pgschema.NameIndexFold(ty)} {
		if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_indexes WHERE schemaname = $1 AND indexname = $2`, schema, name); n != 1 {
			t.Errorf("the index %s is not there after the run", name)
		}
	}
}

// A KG of this generator whose indexes were not all built (a run was stopped in the middle) is finished by the start of a server, through
// AdjustOldSchemas, which is the path that a server takes.
// [REQ-763]
func TestSvmTheStartOfAServerFinishesTheIndexesOfAKGThatIsOfThisGeneratorButNotSettled(t *testing.T) {
	ctx := context.Background()
	st, admin := pgstorerig.IgtOpenStandard(t)
	kg, schema := pgstorerig.SsuOldKG(t, st, admin, 73)
	if _, err := st.AdjustStorageSchema(ctx, kg, pgstorerig.SxStandard(t, true)); err != nil {
		t.Fatal(err)
	}
	rec, err := st.StorageSchema(ctx, kg)
	pgstorerig.NoErr(t, "record", err)
	if rec.GeneratorVersion != pgschema.GeneratorVersion {
		t.Fatalf("the KG is at the generator %d", rec.GeneratorVersion)
	}
	ty := rec.Manifest.Types[0].TypeNo
	fold := pgschema.Qualified(schema, pgschema.NameIndexFold(ty))
	pgstorerig.SxRun(t, admin, `UPDATE pg_index SET indisvalid = false WHERE indexrelid = '`+fold+`'::regclass`)
	pgstorerig.SxRun(t, admin, `DROP INDEX `+pgschema.Qualified(schema, pgschema.NameIndex(ty)))
	pgstorerig.SxRun(t, admin, `UPDATE kg_schema_state SET state = 'index_pending' WHERE kg_id = $1`, kg.String())
	done, err := st.AdjustOldSchemas(ctx)
	pgstorerig.NoErr(t, "start", err)
	if len(done) != 1 || !done[0].Adjusted {
		t.Fatalf("the start did nothing about the KG: %+v", done)
	}
	if n := sxInvalid(t, admin, schema); n != 0 {
		t.Errorf("%d indexes are still invalid", n)
	}
	for _, name := range []string{pgschema.NameIndex(ty), pgschema.NameIndexFold(ty)} {
		if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_indexes WHERE schemaname = $1 AND indexname = $2`, schema, name); n != 1 {
			t.Errorf("the index %s is not there after the start", name)
		}
	}
	if state := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM kg_schema_state WHERE kg_id = $1 AND state = 'ok'`, kg.String()); state != 1 {
		t.Error("the state is not ok after the start")
	}
	again, err := st.AdjustOldSchemas(ctx)
	if pgstorerig.NoErr(t, "start again", err); len(again) != 0 {
		t.Errorf("a settled KG was handled again: %+v", again)
	}
}

// A value whose attribute has no column is not thrown away: the KG is not adjusted and says so; a time seen that is no time stays in prov
// and leaves the column of the time null; the empty time and reference of an old entry are not carried over.
// [REQ-763]
func TestSvmTheAdjustmentKeepsWhatHasNoColumnAndTakesOldTimesAndEmptiesAsTheyAre(t *testing.T) {
	ctx := context.Background()
	st, admin := pgstorerig.IgtOpenStandard(t)
	kg, schema := pgstorerig.SsuOldKG(t, st, admin, 74)
	rec, err := st.StorageSchema(ctx, kg)
	pgstorerig.NoErr(t, "record", err)
	pgstorerig.SxRun(t, admin, `UPDATE kg_schema_state SET generator_version = 4, manifest = jsonb_set(manifest, '{generator_version}', '4') WHERE kg_id = $1`, kg.String())
	for _, ty := range rec.Manifest.Types {
		for _, n := range []string{pgschema.NameIndex(ty.TypeNo), pgschema.NameIndexFold(ty.TypeNo)} {
			pgstorerig.SxRun(t, admin, `DROP INDEX `+pgschema.Qualified(schema, n))
		}
	}
	enum := svmFind(rec)[model.BaseEnum]
	svmOldRow(t, admin, schema, enum, 701, `{"v":"down","g":"fact","b":"observed","s":"not a time","r":""}`)
	common := pgschema.Qualified(schema, pgschema.TableObjectState)
	pgstorerig.SxRun(t, admin, `INSERT INTO `+common+` (obj_no, type_no, prov) VALUES (702, 1, '{"999999":{"v":"precious","g":"fact","b":"observed"}}')`)
	if _, err := st.AdjustOldSchemas(ctx); err == nil || !strings.Contains(err.Error(), "999999") {
		t.Fatalf("a value with no column was adjusted away, or the reason is not given: %v", err)
	}
	if got := ssuGenerator(t, st, kg); got != 4 {
		t.Fatalf("the generator is %d after a refused adjustment", got)
	}
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM `+common+` WHERE obj_no = 702 AND prov->'999999'->>'v' = 'precious'`); n != 1 {
		t.Error("the value with no column was lost")
	}
	pgstorerig.SxRun(t, admin, `DELETE FROM `+common+` WHERE obj_no = 702`)
	if done, err := st.AdjustOldSchemas(ctx); err != nil || len(done) != 1 || !done[0].Adjusted {
		t.Fatalf("the adjustment: %+v, %v", done, err)
	}
	table := pgschema.Qualified(schema, enum.table)
	col, at := pgschema.StateColumn(enum.attrNo), pgschema.StateColumnAt(enum.attrNo)
	var value sql.NullString
	var atNull bool
	var prov string
	pgstorerig.NoErr(t, "row", admin.QueryRow(`SELECT `+col+`, `+at+` IS NULL, prov::text FROM `+table+` WHERE obj_no = 701`).Scan(&value, &atNull, &prov))
	if value.String != "down" || !atNull {
		t.Errorf("the value %q and the time null %v", value.String, atNull)
	}
	var entry map[string]map[string]any
	pgstorerig.NoErr(t, "prov", json.Unmarshal([]byte(prov), &entry))
	e := entry[strconv.Itoa(enum.attrNo)]
	if e["t"] != "not a time" || len(e) != 3 || e["g"] != "fact" || e["b"] != "observed" {
		t.Errorf("the entry is %v: it keeps the text of the time, and no empty reference", e)
	}
}
