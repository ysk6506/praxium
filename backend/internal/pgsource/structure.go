package pgsource

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// What the account of the source is, and may do, as the catalog of the database tells (REQ-111, REQ-671). Both questions read the catalog
// and no table, in one read-only transaction like every statement of this package.

var _ ingest.Structurer = (*Reader)(nil)

// structureSQL lists the columns of the tables and views the account may read, with the place of each in the primary key (0 when it is
// not in it). The two schemas of the catalog are left out.
const structureSQL = `SELECT n.nspname::text, c.relname::text, a.attname::text, pg_catalog.format_type(a.atttypid, a.atttypmod), NOT a.attnotnull, COALESCE(pk.ord, 0)::int
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
LEFT JOIN LATERAL (
  SELECT k.ord FROM pg_catalog.pg_index i, pg_catalog.unnest(i.indkey::int2[]) WITH ORDINALITY AS k(attnum, ord)
  WHERE i.indrelid = c.oid AND i.indisprimary AND k.attnum = a.attnum) pk ON true
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f')
  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_toast'
  AND pg_catalog.has_table_privilege(c.oid, 'SELECT')
ORDER BY n.nspname, c.relname, a.attnum
LIMIT $1`

// Structure gives the tables the account may read. It is a read of the catalog; it counts no row of any table.
func (r *Reader) Structure(ctx context.Context, source string, opts ingest.StructureOptions) ([]ingest.TableInfo, error) {
	if source != r.src.ID {
		return nil, sourceErr(ingest.SrcInternal, "the reader was asked for a source that is not its own", nil)
	}
	limit := opts.MaxColumns
	if limit <= 0 || limit > ingest.DefaultStructureColumns {
		limit = ingest.DefaultStructureColumns
	}
	sess, err := r.open(ctx, secrets.PurposeDiscover)
	if err != nil {
		return nil, err
	}
	defer sess.close()
	if err := sess.connect(ctx); err != nil {
		return nil, err
	}
	var out []ingest.TableInfo
	err = sess.readTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		rows, err := runStmt(ctx, tx, structureSQL, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		var acc tableAccumulator
		for rows.Next() {
			var schema, table, col, typ string
			var nullable bool
			var ord int
			if err := rows.Scan(&schema, &table, &col, &typ, &nullable, &ord); err != nil {
				return err
			}
			acc.add(schema, table, ingest.ColumnInfo{Name: col, Type: typ, Nullable: nullable}, ord)
		}
		out = acc.done()
		return rows.Err()
	})
	return out, err
}

// tableAccumulator makes the tables of the rows of the catalog, which come by table and by the place of the column.
type tableAccumulator struct {
	tables []ingest.TableInfo
	keys   []keyedColumn
}

type keyedColumn struct {
	ord  int
	name string
}

// add puts a column in the table it belongs to (a new table when the schema or the name changes); ord is its place in the primary key, 0 for none.
func (a *tableAccumulator) add(schema, table string, col ingest.ColumnInfo, ord int) {
	if n := len(a.tables); n == 0 || a.tables[n-1].Schema != schema || a.tables[n-1].Name != table {
		a.closeTable()
		a.tables = append(a.tables, ingest.TableInfo{Schema: schema, Name: table})
	}
	t := &a.tables[len(a.tables)-1]
	t.Columns = append(t.Columns, col)
	if ord > 0 {
		a.keys = append(a.keys, keyedColumn{ord: ord, name: col.Name})
	}
}

// closeTable gives the table that was being made its primary key, in the order of the key.
func (a *tableAccumulator) closeTable() {
	if len(a.tables) == 0 {
		return
	}
	t := &a.tables[len(a.tables)-1]
	for i := 1; i <= len(a.keys); i++ {
		for _, k := range a.keys {
			if k.ord == i {
				t.PrimaryKey = append(t.PrimaryKey, k.name)
			}
		}
	}
	a.keys = nil
}

func (a *tableAccumulator) done() []ingest.TableInfo {
	a.closeTable()
	return a.tables
}

// writeSQL counts the tables the account may change, and says whether the account is a superuser or may create in the database.
const writeSQL = `SELECT
  (SELECT pg_catalog.count(*) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
    WHERE c.relkind IN ('r', 'p') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_toast'
      AND (pg_catalog.has_table_privilege(c.oid, 'INSERT') OR pg_catalog.has_table_privilege(c.oid, 'UPDATE')
        OR pg_catalog.has_table_privilege(c.oid, 'DELETE') OR pg_catalog.has_table_privilege(c.oid, 'TRUNCATE')))::int,
  COALESCE((SELECT rolsuper FROM pg_catalog.pg_roles WHERE rolname = current_user), false),
  pg_catalog.has_database_privilege(pg_catalog.current_database(), 'CREATE')`

// writeAccess is what the account may change in the database.
type writeAccess struct {
	tables           int
	super, canCreate bool
}

// probeWrites asks the database what the account may write. A source is only read and the account of a source should be one that can only
// read: a check says so when it is not, and says that it could not tell when it could not ask (REQ-671).
func (s *session) probeWrites(ctx context.Context) (w writeAccess, err error) {
	err = s.readTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		rows, err := runStmt(ctx, tx, writeSQL)
		if err != nil {
			return err
		}
		defer rows.Close()
		if !rows.Next() {
			return rows.Err()
		}
		if err := rows.Scan(&w.tables, &w.super, &w.canCreate); err != nil {
			return err
		}
		return rows.Err()
	})
	return w, err
}

// writeNote is the note of a check about what the account may write: none when the account can only read.
func writeNote(ctx context.Context, s *session) *ingest.CheckNote {
	w, err := s.probeWrites(ctx)
	switch {
	case err != nil:
		return &ingest.CheckNote{Code: ingest.NoteWriteUnknown, Message: "what the account of the source may write could not be checked, so it is not known whether the account can only read"}
	case w.super:
		return &ingest.CheckNote{Code: ingest.NoteWriteAccess, Message: "the account of the source is a superuser: it can change everything in the database; give the source an account that can only read"}
	case w.tables > 0 || w.canCreate:
		msg := "the account of the source may change " + itoa(w.tables) + " tables"
		if w.canCreate {
			msg += " and may create objects in the database"
		}
		return &ingest.CheckNote{Code: ingest.NoteWriteAccess, Message: msg + "; give the source an account that can only read"}
	}
	return nil
}
