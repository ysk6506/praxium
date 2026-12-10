package pgstore

import (
	"context"
	"database/sql"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The counts of the quality of a KG (graph.QualityCounter, ADR-0219). The database counts, one statement for each thing counted of each type of the KG, in the
// one transaction of the read, so that the counts are of one state and no row of an object leaves the database: what the reader holds is a few numbers for
// each type and attribute, however many objects there are. The read has the limits of the role that scans (a statement may take minutes, where the read of an
// answer takes seconds), and it only counts the newest state: a head that is being written is not counted (ok is false) and the reader asks again.

// QualityCounts implements graph.QualityCounter.
func (sn *kgSnapshot) QualityCounts(ctx context.Context) ([]graph.TypeQuality, bool, error) {
	var out []graph.TypeQuality
	counted := false
	err := sn.readAs(ctx, pgconn.RoleBulk, func(tx *sql.Tx, newest bool) error {
		if !newest {
			return nil
		}
		counted = true
		for _, t := range sn.a.rec.Manifest.Types {
			tq, err := sn.countType(ctx, tx, t.TypeNo)
			if err != nil {
				return err
			}
			if tq.Objects > 0 {
				out = append(out, tq)
			}
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, counted, nil
}

// countType counts one type: its objects and names, the objects no link is at, and the attributes its documents hold.
func (sn *kgSnapshot) countType(ctx context.Context, tx *sql.Tx, typeNo int) (graph.TypeQuality, error) {
	tq := graph.TypeQuality{TypeNo: typeNo, Attrs: map[int]graph.AttrQuality{}}
	table, link := sn.a.typeTable(typeNo), sn.a.t(pgschema.TableLink)
	// The name is compared without its case, as the measure of a snapshot of another store does. The name of the database says how far lower() reaches.
	var named, distinct int64
	err := tx.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE name <> ''), count(DISTINCT lower(name)) FILTER (WHERE name <> '') FROM `+table).
		Scan(&tq.Objects, &named, &distinct)
	if err != nil {
		return tq, dbErr(err, "count the objects of a type")
	}
	if tq.Objects == 0 {
		return tq, nil
	}
	tq.Duplicates = named - distinct
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` t WHERE NOT EXISTS (SELECT 1 FROM `+link+` l WHERE l.src = t.obj_no)
		AND NOT EXISTS (SELECT 1 FROM `+link+` l WHERE l.dst = t.obj_no)`).Scan(&tq.Orphans)
	if err != nil {
		return tq, dbErr(err, "count the objects of a type that no link is at")
	}
	// A value that is JSON null is no value; a key without a value neither. Only the attributes the documents hold are counted (a state is kept apart).
	rows, err := tx.QueryContext(ctx, `SELECT k.key, count(*) FILTER (WHERE has), count(*) FILTER (WHERE has AND k.value->>'g' = 'fact'),
		count(*) FILTER (WHERE has AND k.value->>'g' = 'assumed')
		FROM `+table+` t CROSS JOIN LATERAL jsonb_each(t.doc) k CROSS JOIN LATERAL (SELECT jsonb_typeof(k.value->'v') NOT IN ('null') AS has) h GROUP BY k.key`)
	if err != nil {
		return tq, dbErr(err, "count the attributes of a type")
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var a graph.AttrQuality
		if err := rows.Scan(&key, &a.Present, &a.Fact, &a.Assumed); err != nil {
			return tq, dbErr(err, "read the counts of an attribute")
		}
		no, err := strconv.Atoi(key)
		if err != nil {
			continue
		}
		tq.Attrs[no] = a
	}
	return tq, dbErr(rows.Err(), "count the attributes of a type")
}
