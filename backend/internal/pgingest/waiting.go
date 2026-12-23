package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// SetAsideWaiting takes the problems of the feeds and link definitions given, of the three kinds a source that is not collected yet explains (a value
// with no object, a link whose end is not there, a parent that is not there), out of the problems of the run and counts by kind those of the run's own source under "waiting"
// in its counts (REQ-478, ADR-0205): see ingest.WaitingKeeper. The references of the rows stay unresolved, so a later run reads the rows again. The
// statement takes the rows away and keeps the count in one step, and a second call finds nothing to take and leaves the count as it is.
func (s *Store) SetAsideWaiting(ctx context.Context, l ingest.RunLease, refs []ingest.WaitingRef) (map[string]int, error) {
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
	var text []byte
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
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
			"UPDATE "+pgschema.TableSyncRun+" SET "+pgschema.ColCounts+" = CASE WHEN EXISTS (SELECT 1 FROM a) THEN "+pgschema.ColCounts+
			" || jsonb_build_object('waiting', (SELECT jsonb_object_agg(k, n) FROM a), 'waiting_refs', (SELECT jsonb_object_agg(ref, n) FROM b)) ELSE "+pgschema.ColCounts+" END, "+
			pgschema.ColLeaseUntil+" = "+lease("$3")+
			", "+pgschema.ColUpdatedAt+" = now() WHERE "+guard()+" RETURNING COALESCE("+pgschema.ColCounts+" -> 'waiting', '{}'::jsonb)",
			l.No, l.Attempt, l.Term.Seconds(), textArray(srcs), textArray(defs), textArray(keys)).Scan(&text)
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
