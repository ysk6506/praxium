package pgingest

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The problems of the definitions made again (ADR-0146). A run whose definitions are not the ones its source applied last identifies every
// open record again from its cells (ADR-0130), and the problems the definitions give the cells of a record (a feed that forms no key, a
// wrong cell of a feed that makes objects) are the receiving's: a record that was not received now keeps the ones it got by the former
// definitions. Go makes them again with the keys of the records it reads again, and the unit that writes the keys writes them to the
// problems of the run, for the records of the run's source. The cleaning puts them in the place of the ones the records had (settle_sql.go).
//
// The receiving counted the problems of every row it read, the rows that did not change included, so the problems made again of a record
// whose row the run received are counted by kind apart (identState.Reread), and the count of the problems of the run leaves them out: a
// problem is counted once, and a record the run did not read (a dataset not given, a row not shown) adds its problems to the count.

// rechkSQL writes the problems Go made again of the records of a unit that are of the run's source ($6), and gives by kind how many of them
// are of records whose row the run received. A record is found by its number, and its row received by the index of the rows received
// (stage_record_key): each is one probe for a problem, so a unit reads what goes with its problems.
const rechkSQL = "WITH u AS (SELECT * FROM unnest($1::text::bigint[], $2::text::int[], $3::text[], $4::text[], $5::text[]) AS u(rid, def_no, field, kind, reason)), " +
	"c AS MATERIALIZED (SELECT u.rid, u.def_no, u.field, u.kind, u.reason, " +
	"((SELECT true FROM {stage} s WHERE s.dataset_no = x.dataset_no AND s.key = x.key AND s.row_no >= 0 LIMIT 1) IS NOT NULL) AS reread FROM u " +
	"CROSS JOIN LATERAL (SELECT x.dataset_no, x.key FROM {rec} x WHERE x.rid = u.rid AND x.src_no = $6 OFFSET 0) x), " +
	"ins AS (INSERT INTO {prob} (rid, def_no, field, kind, reason) SELECT rid, def_no, field, kind, reason FROM c RETURNING 1) " +
	"SELECT kind, count(*) FILTER (WHERE reread) FROM c GROUP BY kind ORDER BY kind"

// putRechecked writes the problems Go made again of the records of a unit, when the identification makes them again.
func (r *identRun) putRechecked(ctx context.Context, tx *sql.Tx, rows []ingest.RebuiltRow) error {
	if !r.st.Recheck {
		return nil
	}
	var rids, defs, fields, kinds, reasons []string
	for _, row := range rows {
		for _, p := range row.Problems {
			rids, defs = append(rids, strconv.FormatInt(row.Rid, 10)), append(defs, strconv.Itoa(pgschema.ProblemDefOfFeed(p.Feed)))
			fields, kinds, reasons = append(fields, p.Field), append(kinds, p.Kind), append(reasons, p.Reason)
		}
	}
	if len(rids) == 0 {
		return nil
	}
	q := strings.NewReplacer("{stage}", r.t(pgschema.SourcePartition(pgschema.TableStageRecord, r.srcNo)), "{rec}", r.t(pgschema.TableCalcRecord),
		"{prob}", r.t(pgschema.TableCalcProblem)).Replace(rechkSQL)
	args := []any{textArray(rids), textArray(defs), textArray(fields), textArray(kinds), textArray(reasons), r.srcNo}
	r.saw(tx, "write the problems made again", q, args...)
	rs, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return dbErr(err, "write the problems made again")
	}
	defer func() { _ = rs.Close() }()
	for rs.Next() {
		var kind string
		var reread int
		if err := rs.Scan(&kind, &reread); err != nil {
			return dbErr(err, "count the problems made again")
		}
		if reread > 0 {
			if r.st.Reread == nil {
				r.st.Reread = map[string]int{}
			}
			r.st.Reread[kind] += reread
		}
	}
	return dbErr(rs.Err(), "count the problems made again")
}
