package pgingest

import (
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// waitingKey is the condition on a row of the references (the alias is given) that says the reference waits for the end key that no
// reference of the To side gives (ADR-0234): it is the end of a link that a key of the To side finds (the definitions the run was told
// of, ingest.IdentifyStart.KeyLinks), it is unresolved (and no link, held or lost claim), and no reference of the To side of the same source and definition has
// its key with an object. What it waits for is such a reference: the record that gives it is a record of the run that has it, and the
// expansion reads the records that wait for the key of an end that a record of the run gives (rule key_new), so the reference needs no
// place among the starting records of the runs that give no such end. The index of the keys of the references (role, definition, key) is the
// index of what is waited for. It is empty when the run was told of no definition.
func (r *identRun) waitingKey(alias string) string {
	if r.legacy || len(r.st.KeyLinks) == 0 {
		return ""
	}
	var srcs, defs []string
	for _, k := range r.st.KeyLinks {
		srcs, defs = append(srcs, strconv.FormatInt(k.SrcNo, 10)), append(defs, strconv.Itoa(k.Defs))
	}
	// a link that waits for a source that is not collected is read as ever: the run sets its problems aside, and counts them (ingest.WaitingKeeper)
	var wsrcs, wdefs []string
	for _, w := range r.st.Waiting {
		if w.Link {
			wsrcs, wdefs = append(wsrcs, strconv.FormatInt(w.SrcNo, 10)), append(wdefs, strconv.Itoa(w.Def))
		}
	}
	a := alias + "."
	notWaited := ""
	if len(wsrcs) > 0 {
		notWaited = " AND NOT EXISTS (SELECT 1 FROM unnest('{" + strings.Join(wsrcs, ",") + "}'::int[], '{" + strings.Join(wdefs, ",") + "}'::int[]) AS w(src_no, def_no) WHERE w.src_no = " +
			a + "src_no AND w.def_no = " + a + "def_no)"
	}
	return "(" + a + "role = " + strconv.Itoa(int(pgschema.RefRoleLinkFrom)) + " AND " + a + "state = " + strconv.Itoa(int(pgschema.RefUnresolved)) +
		" AND " + a + "target_no IS NULL AND " + a + "lookup_hash IS NOT NULL AND EXISTS (SELECT 1 FROM unnest('{" + strings.Join(srcs, ",") + "}'::int[], '{" +
		strings.Join(defs, ",") + "}'::int[]) AS d(src_no, defs) WHERE d.src_no = " + a + "src_no AND " + a + "def_no < d.defs) AND NOT EXISTS (SELECT 1 FROM " +
		r.t(pgschema.TableRecordRef) + " y WHERE y.role = " + strconv.Itoa(int(pgschema.RefRoleLinkTo)) + " AND y.def_no = " + a + "def_no AND y.lookup_hash = " +
		a + "lookup_hash AND y.src_no = " + a + "src_no AND y.target_no IS NOT NULL)" + notWaited + ")"
}

// skippedProblems is the problems the references that the identification left out (waitingKey) keep, counted by kind as rows of a query (k, n): the
// problems of the records of the run's source (own) or of the other sources, of the records that are not records of the run (a record that the
// expansion read has its problems made again, and they are in the problems of the run). They are what the run would have counted had it read
// the records: the computation of a record makes the problems it has, and what the settling of an earlier run kept is those. It is empty when the
// run left no reference out. The table of the run (sync_run) is the one the statement it is in updates.
func (r *identRun) skippedProblems(own bool) string {
	waiting := r.waitingKey("x")
	if waiting == "" {
		return ""
	}
	notDormant := ""
	if dormant := r.dormantRef("x"); dormant != "" {
		notDormant = " AND NOT " + dormant
	}
	side := " <> "
	if own {
		side = " = "
	}
	return " UNION ALL SELECT p." + pgschema.ColKind + " AS k, count(*) AS n FROM " + r.t(pgschema.TableRecordProblem) + " p JOIN (SELECT DISTINCT x.src_no, x.dataset_no, x.key FROM " +
		r.t(pgschema.TableRecordRef) + " x WHERE " + waiting + notDormant + " AND x.src_no = ANY(" + r.planSources() + ") AND NOT EXISTS (SELECT 1 FROM " + r.t(pgschema.TableCalcRecord) +
		" c WHERE c.src_no = x.src_no AND c.dataset_no = x.dataset_no AND c.key = x.key)) s ON s.src_no = p.src_no AND s.dataset_no = p.dataset_no AND s.key = p.key WHERE s.src_no" +
		side + pgschema.TableSyncRun + "." + pgschema.ColSrcNo + " GROUP BY 1"
}
