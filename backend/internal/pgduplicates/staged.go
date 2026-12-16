package pgduplicates

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

var _ duplicates.Existing = (*Index)(nil)

// StagedNew reads the objects the run of a trial would make that the KG does not have yet, from the staged objects in the schema of the trial (the run waits for its
// review there), with the identifiers each would claim: at most limit objects, by their numbers. more says there were others. It reads, and writes nothing.
func StagedNew(ctx context.Context, pool *pgconn.Pool, trialSchema string, limit int) (out []duplicates.NewObject, more bool, err error) {
	obj, ident := pgschema.Qualified(trialSchema, pgschema.TableStageObject), pgschema.Qualified(trialSchema, pgschema.TableStageIdent)
	q := `SELECT o.obj_no, o.ref, o.type_no, o.name, o.doc::text, o.source_refs::text, i.scheme, i.value, i.scope
		FROM (SELECT * FROM ` + obj + ` WHERE is_new ORDER BY obj_no LIMIT $1) o LEFT JOIN ` + ident + ` i ON i.obj_no = o.obj_no ORDER BY o.obj_no, i.scheme, i.value, i.scope`
	var total int
	err = pool.Tx(ctx, pgconn.RoleApplier, true, func(tx *sql.Tx) error {
		if e := tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM `+obj+` WHERE is_new LIMIT $1) c`, limit+1).Scan(&total); e != nil {
			return e
		}
		rows, e := tx.QueryContext(ctx, q, limit)
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		last := int64(-1)
		for rows.Next() {
			var (
				doc, srefs          string
				ref, name           string
				typeNo              int
				objNo               int64
				scheme, value, scop sql.NullString
			)
			if e := rows.Scan(&objNo, &ref, &typeNo, &name, &doc, &srefs, &scheme, &value, &scop); e != nil {
				return e
			}
			if objNo != last {
				id, e := kernel.ParseID[graph.ObjectKind](ref)
				if e != nil {
					return e
				}
				attrs, e := DecodeDoc([]byte(doc))
				if e != nil {
					return e
				}
				var refs []string
				if e := json.Unmarshal([]byte(srefs), &refs); e != nil {
					return e
				}
				out = append(out, duplicates.NewObject{Row: graph.ObjectRow{ID: id, TypeNo: typeNo, Name: name, Attrs: attrs, SourceRefs: refs}})
				last = objNo
			}
			if scheme.Valid {
				n := &out[len(out)-1]
				n.Idents = append(n.Idents, graph.IdentifierRecord{Object: n.Row.ID, Scheme: scheme.String, Value: value.String, Scope: scop.String})
			}
		}
		return rows.Err()
	})
	return out, total > limit, pgconn.DBErr(err, "read the objects a trial would make")
}
