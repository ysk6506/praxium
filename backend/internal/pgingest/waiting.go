package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// SetAsideWaiting takes the problems of the feeds and link definitions given, of the three kinds a source that is not collected yet explains (a value
// with no object, a link whose end is not there, a parent that is not there), out of the problems of the run and counts by kind those of the run's own source under "waiting"
// in its counts (REQ-478, ADR-0205): see ingest.WaitingKeeper. The references of the rows stay unresolved, so a later run reads the rows again. The
// statement takes the rows away and keeps the count in one step, and a second call finds nothing to take and leaves the count as it is.
func (s *Store) SetAsideWaiting(ctx context.Context, l ingest.RunLease, refs []ingest.WaitingRef, waited []ingest.WaitedRef) (map[string]int, error) {
	if len(refs) == 0 {
		return map[string]int{}, nil
	}
	srcs, defs, keys := make([]string, 0, len(refs)), make([]string, 0, len(refs)), make([]string, 0, len(refs))
	for _, r := range refs {
		def := pgschema.ProblemDefOfFeed(r.Def)
		if r.Link {
			def = pgschema.ProblemDefOfLink(r.Def)
		}
		srcs, defs, keys = append(srcs, strconv.FormatInt(r.SrcNo, 10)), append(defs, strconv.Itoa(def)), append(keys, r.Key())
	}
	whole, err := json.Marshal(waited)
	if err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "write what waits of the KG")
	}
	var text []byte
	err = s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		r, err := s.mustDiff(ctx, tx, l, true)
		if err != nil {
			return err
		}
		if !r.st.Finished {
			return kernel.Errorf(ingest.CodeRunStage, "the difference of the run %d is not done, so its problems are not set aside", l.No)
		}
		calc, rec := r.sp.Ref(pgschema.TableCalcProblem), r.sp.Ref(pgschema.TableCalcRecord)
		kinds := stlKinds(pgschema.ProblemOrphanValue, pgschema.ProblemLinkTarget, pgschema.ProblemContextParent)
		err = tx.QueryRowContext(ctx, "WITH w AS (SELECT u.src_no, u.def_no, u.ref FROM unnest($4::text::int[], $5::text::int[], $6::text::text[]) AS u(src_no, def_no, ref)), "+
			"d AS (DELETE FROM "+calc+" p USING "+rec+" c, w WHERE c.rid = p.rid AND c."+pgschema.ColSrcNo+" = w.src_no AND p.def_no = w.def_no AND p."+pgschema.ColKind+" IN ("+kinds+") "+
			"RETURNING p."+pgschema.ColKind+" AS k, w.ref AS ref, w.src_no AS src), "+
			// the problems of every source that waits are taken out, and only the lines of the run's own source are counted: a report counts its run's range (ADR-0259, ADR-0265)
			"o AS (SELECT k, ref FROM d WHERE src = (SELECT "+pgschema.ColSrcNo+" FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1)), "+
			"a AS (SELECT k, count(*) AS n FROM o GROUP BY k), b AS (SELECT ref, count(*) AS n FROM o GROUP BY ref) "+
			"UPDATE "+pgschema.TableSyncRun+" SET "+pgschema.ColCounts+" = jsonb_build_object('waiting_now', $7::jsonb) || CASE WHEN EXISTS (SELECT 1 FROM a) THEN "+pgschema.ColCounts+
			" || jsonb_build_object('waiting', (SELECT jsonb_object_agg(k, n) FROM a), 'waiting_refs', (SELECT jsonb_object_agg(ref, n) FROM b)) ELSE "+pgschema.ColCounts+" END, "+
			pgschema.ColLeaseUntil+" = "+lease("$3")+
			", "+pgschema.ColUpdatedAt+" = now() WHERE "+guard()+" RETURNING COALESCE("+pgschema.ColCounts+" -> 'waiting', '{}'::jsonb)",
			l.No, l.Attempt, l.Term.Seconds(), textArray(srcs), textArray(defs), textArray(keys), string(whole)).Scan(&text)
		return dbErr(err, "set aside what waits for a source that is not collected")
	})
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	if err := json.Unmarshal(text, &out); err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "read what the run set aside")
	}
	return out, nil
}

var _ ingest.WaitingKeeper = (*Store)(nil)

// WaitingNow counts the rows of the KG that wait for a source that is not collected, as they are now: the references that the newest run that succeeded says wait, and of
// them the records that are not solved. A row that waits for two sources is counted for each.
func (s *Store) WaitingNow(ctx context.Context, kg graph.KGID) ([]ingest.WaitingFor, error) {
	var out []ingest.WaitingFor
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		var whole []byte
		err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColCounts+" -> 'waiting_now' FROM "+pgschema.TableSyncRun+" WHERE kg_id = $1 AND "+pgschema.ColStage+" = $2 ORDER BY "+
			pgschema.ColUpdatedAt+" DESC, "+pgschema.ColRunNo+" DESC LIMIT 1", kg.String(), string(ingest.RunSucceeded)).Scan(&whole)
		if errors.Is(err, sql.ErrNoRows) || err == nil && len(whole) == 0 {
			return nil
		}
		if err != nil {
			return dbErr(err, "read what waits of the KG")
		}
		sp, err := s.spaceOfRun(ctx, tx, kg.String())
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "WITH w AS (SELECT * FROM jsonb_to_recordset($1::jsonb) AS w(src int, def int, link boolean, source text, reason text)), "+
			"x AS (SELECT DISTINCT w.source, w.reason, w.link, w.def, r.src_no, r.dataset_no, r.key FROM w JOIN "+sp.Ref(pgschema.TableRecordRef)+
			" r ON r.src_no = w.src AND r.def_no = w.def AND r.state = $2 AND CASE WHEN w.link THEN r.role IN ($3, $4) ELSE r.role = $5 END) "+
			"SELECT source, reason, count(*) FROM x GROUP BY 1, 2 ORDER BY 1, 2",
			string(whole), pgschema.RefUnresolved, pgschema.RefRoleLinkFrom, pgschema.RefRoleLinkTo, pgschema.RefRoleIdentity)
		if err != nil {
			return dbErr(err, "count what waits of the KG")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var w ingest.WaitingFor
			if err := rows.Scan(&w.Source, &w.Reason, &w.Count); err != nil {
				return dbErr(err, "read a count of what waits")
			}
			out = append(out, w)
		}
		return dbErr(rows.Err(), "count what waits of the KG")
	})
	return out, err
}
