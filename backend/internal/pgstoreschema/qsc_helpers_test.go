package pgstoreschema

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"strings"
	"testing"
)

const qscSecretSerial = "SN-OPEN"

const qscCPUs = 8

const qscSecretBoot = "boot-secret"

func qscEntry(value any) string {
	return fmt.Sprintf(`{"v": %v, "g": 0, "b": "configured", "t": "2026-01-01T00:00:00Z", "r": "rec-1"}`, value)
}

func qscDoc(serial string, extra ...string) string {
	parts := []string{`"10": ` + qscEntry(`"`+serial+`"`), `"11": ` + qscEntry(qscCPUs), `"12": ` + qscEntry(`"`+qscSecretBoot+`"`)}
	return "{" + strings.Join(append(parts, extra...), ", ") + "}"
}

// qscRow puts an object into the registry and the table of its type.
func qscRow(t *testing.T, w *pgstorerig.QscWorld, no, typeNo int, seqFrom int, doc string) {
	t.Helper()
	pgstorerig.SxRun(t, w.Admin, fmt.Sprintf(`INSERT INTO %s (obj_no, ref, type_no, name, min_grade, seq_from) VALUES ($1::bigint, 'ref-'||$1::bigint::text, $2, 'obj'||$1::bigint::text, 0, $3)`,
		pgschema.Qualified(w.Schema, pgschema.TableObject)), no, typeNo, seqFrom)
	pgstorerig.SxRun(t, w.Admin, fmt.Sprintf(`INSERT INTO %s (obj_no, ref, name, min_grade, doc, content_hash, row_hash, seq_from)
		VALUES ($1::bigint, 'ref-'||$1::bigint::text, 'obj'||$1::bigint::text, 0, $2::jsonb, '\x00', '\x00', $3)`, pgschema.Qualified(w.Schema, pgschema.TypeTable(typeNo))), no, doc, seqFrom)
}

// qscOpen makes the KG: object 1 (a machine, changed at 3, it was another serial before), object 2 (a server), and object 3 (a server of an
// apply that is not readable yet, at 5), with the head at 3.
func qscOpen(t *testing.T) *pgstorerig.QscWorld {
	t.Helper()
	st, admin := pgstorerig.SxOpen(t)
	rec, err := st.CreateStorageSchema(context.Background(), pgstorerig.SxKG(t, 1), pgstorerig.QscModel(t))
	if err != nil {
		t.Fatal(err)
	}
	w := &pgstorerig.QscWorld{St: st, Admin: admin, No: rec.KGNo, Schema: rec.Schema(), Token: pgstorerig.SxText(t, admin, `SELECT token FROM install_token`)}
	pgstorerig.SxRun(t, admin, fmt.Sprintf(`INSERT INTO %s (id, state, hash_sum, input_digest, applied_seq, readable_through, history_floor) VALUES (1, 'serving', '\x00', '\x00', 5, 3, 0)`,
		pgschema.Qualified(w.Schema, pgschema.TableHead)))
	qscRow(t, w, 1, 1, 3, qscDoc("SN-NEW"))
	qscRow(t, w, 2, 2, 1, qscDoc(qscSecretSerial, `"20": `+qscEntry(`"bay-1"`)))
	qscRow(t, w, 3, 2, 5, qscDoc("SN-LATE", `"20": `+qscEntry(`"bay-2"`)))
	pgstorerig.SxRun(t, admin, fmt.Sprintf(`INSERT INTO %s (obj_no, type_no, name, min_grade, doc, content_hash, row_hash, seq_from, seq_to)
		VALUES (1, 1, 'obj1', 0, $1::jsonb, '\x00', '\x00', 1, 3)`, pgschema.Qualified(w.Schema, pgschema.TableObjectHist)), qscDoc(qscSecretSerial))
	qscVolatile(t, w)
	qscChanges(t, w)
	return w
}

// qscVolatile gives object 1 a temperature and a coolant level.
func qscVolatile(t *testing.T, w *pgstorerig.QscWorld) {
	t.Helper()
	pgstorerig.SxRun(t, w.Admin, fmt.Sprintf(`INSERT INTO %s (obj_no, type_no, %s, %s, prov) VALUES (1, 1, 41.5, 77.5, $1::jsonb)`,
		pgschema.Qualified(w.Schema, pgschema.TableObjectState), pgschema.QuoteIdent(pgschema.StateColumn(13)), pgschema.QuoteIdent(pgschema.StateColumn(14))),
		`{"13": `+qscEntry(`41.5`)+`, "14": `+qscEntry(`77.5`)+`}`)
	pgstorerig.SxRun(t, w.Admin, fmt.Sprintf(`INSERT INTO %s (obj_no, %s, prov) VALUES (2, 1200, $1::jsonb)`,
		pgschema.Qualified(w.Schema, pgschema.StateTable(2)), pgschema.QuoteIdent(pgschema.StateColumn(21))), `{"21": `+qscEntry(`1200`)+`}`)
}

// qscChanges writes one change that added object 1 and two changes of the volatile values.
func qscChanges(t *testing.T, w *pgstorerig.QscWorld) {
	t.Helper()
	pgstorerig.SxRun(t, w.Admin, fmt.Sprintf(`INSERT INTO %s (change_seq, kind, source_id, apply_id, chunk_no, chunk_count, ingest_seq, attempt, applied_at, objects, links)
		VALUES (2, 'apply', 's', 'a', 0, 1, 1, 1, now(), 1, 0)`, pgschema.Qualified(w.Schema, pgschema.TableChangeBatch)))
	pgstorerig.SxRun(t, w.Admin, fmt.Sprintf(`INSERT INTO %s (change_seq, entity_kind, entity_no, change_kind, ord) VALUES (2, %d, 1, %d, 0)`,
		pgschema.Qualified(w.Schema, pgschema.TableChangeEntry), pgschema.EntityKindObject, pgschema.ChangeKindAdded))
	for _, no := range []int{13, 14} {
		pgstorerig.SxRun(t, w.Admin, fmt.Sprintf(`INSERT INTO %s (change_seq, obj_no, attr_no, value_mark) VALUES (2, 1, %d, 'm')`, pgschema.Qualified(w.Schema, pgschema.TableLightChange), no))
	}
}

// qscColumns are the names of the columns a query answers with.
func qscColumns(t *testing.T, tx *sql.Tx, query string) []string {
	t.Helper()
	rows, err := tx.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	return cols
}

func qscHas(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
