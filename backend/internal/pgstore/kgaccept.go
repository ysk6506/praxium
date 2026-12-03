package pgstore

import (
	"context"
	"database/sql"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The acceptance (ADR-0142 decision 20, ADR-0164): a server behind the definitions a KG writes with (a program taken back to a release
// before) reads the KG at once and is refused its writes (server_behind); a person takes the KG back to the server's definitions with
// one command that shows first what it will do. The acceptance writes one row of the record (the cause accept) under the KG's lease and
// makes the query schemas again from the server's model, one name to a transaction. The physical shape and its record are not touched:
// the shape holds the server's model already (the acceptance is refused otherwise), and what only the newer model has stays in it.

// AcceptSide is one side of an acceptance: a definition set by its number, its effective hash, the hash of its model and the hash of
// the standard model of the build that wrote it (zero when the record does not say).
type AcceptSide struct {
	SetNo     int64
	SetHash   kernel.Hash
	ModelHash kernel.Hash
	Standard  kernel.Hash
}

// Leaving is what of one type of the shape the model of the server has not: the attributes whose values the next run leaves out of the
// rows of now (they stay in the history), and the objects that have a value of one of them now. Whole says the server's model has not
// the type at all.
type Leaving struct {
	TypeNo  int
	Attrs   []int
	Whole   bool
	Objects int64
	// Estimated says Objects is worked out from a sample of the pages of the table: the table has more rows than AcceptCountLimit.
	Estimated bool
	docs      []int
	state     []int
}

// Acceptance is what an acceptance of a KG finds, and did.
type Acceptance struct {
	KG graph.KGID
	// Behind says the server is behind the definitions the KG writes with: the acceptance takes the KG back to the server's. False is
	// nothing to do: the server writes with what the KG writes with, or is ahead of it and moves the KG itself when it follows.
	Behind bool
	// From is what the KG writes with, To what the server holds.
	From, To AcceptSide
	// Leaving are the types the shape has more of than the server's model, in the order of their numbers; none when there is nothing to do.
	Leaving []Leaving
	// Accepted says the row was written, from the change FromSeq on.
	Accepted bool
	FromSeq  int64
}

// AcceptCountLimit is the most rows of a table whose objects with a leaving value are counted one by one: a larger table is counted on
// a sample of its pages and the number is an estimate (ADR-0164, the cost measured there).
const AcceptCountLimit = 2_000_000

// PreviewAccept judges an acceptance of the KG by this server and counts what would leave the rows of now; it writes nothing. A KG
// whose storage schema this build cannot take back is refused with CodeSchemaMismatch and its reason: generator_ahead (a newer build
// made the shape: the way back is the backup from before the upgrade), generator_behind (a server of this build brings it up when it
// starts) and not_additive (the shape and the server's model conflict, or the shape has no place for the model).
func (s *Store) PreviewAccept(ctx context.Context, kg graph.KGID) (Acceptance, error) {
	a, err := s.acceptBegin(ctx, kg)
	var out Acceptance
	if err == nil {
		err = a.sh.tx(ctx, RoleAPIRead, true, func(tx *sql.Tx) error {
			out, _, _, err = acceptNow(ctx, tx, a)
			return err
		})
	}
	for i := 0; err == nil && out.Behind && i < len(out.Leaving); i++ {
		err = s.countLeaving(ctx, a, &out.Leaving[i], AcceptCountLimit)
	}
	if err != nil {
		return Acceptance{}, err
	}
	return out, nil
}

// AcceptDefinitions takes the KG back to the definitions of this server, under the lease of the request, at now. It judges again in the
// transaction that writes (the counts are the preview's): nothing to do writes nothing, and a refusal is the preview's. It needs the
// lease to be the KG's and alive, an engine not older than the applied one, and no abandon or chunked apply half done, as a move of the
// definitions does. The query schemas are made from the server's model after the row is written, one name to a transaction; a stop
// there leaves the row, and the next start of a server of this build makes them (AdjustOldSchemas, an extension of the same model).
func (s *Store) AcceptDefinitions(ctx context.Context, kg graph.KGID, lease graph.Lease, now time.Time) (Acceptance, error) {
	a, err := s.acceptBegin(ctx, kg)
	if err != nil {
		return Acceptance{}, err
	}
	var out Acceptance
	var rec SchemaRecord
	err = a.sh.tx(ctx, RoleApplier, false, func(tx *sql.Tx) error {
		cur, err := s.acceptHeld(ctx, tx, a, lease, now)
		var w writing
		if err == nil {
			out, rec, w, err = acceptNow(ctx, tx, a)
		}
		if err != nil || !out.Behind {
			return err
		}
		req := graph.AdoptRequest{KG: kg, SetNo: out.To.SetNo, SetHash: out.To.SetHash, ModelHash: out.To.ModelHash, Cause: graph.DefinitionsAccept, Now: now}
		ev := req.Event(w.Ordinal+1, cur.generation, cur.head.AppliedSeq)
		out.Accepted, out.FromSeq = true, ev.FromSeq
		return insertDefinition(ctx, tx, kg, ev, out.To.Standard, "write the acceptance of the definitions of the KG")
	})
	s.forget(kg)
	if err != nil || !out.Accepted {
		return out, err
	}
	return out, s.acceptQuery(ctx, a, rec)
}

// acceptBegin finds the KG again: an acceptance judges what is in the database, not what the store kept.
func (s *Store) acceptBegin(ctx context.Context, kg graph.KGID) (*kgAccess, error) {
	s.forget(kg)
	return s.access(ctx, kg)
}

// acceptHeld checks the head and the lease in the writing transaction, as AdoptDefinitions does.
func (s *Store) acceptHeld(ctx context.Context, tx *sql.Tx, a *kgAccess, lease graph.Lease, now time.Time) (kgHeadRow, error) {
	cur, err := loadKGHead(ctx, tx, a, true)
	var held kgLease
	switch {
	case err != nil:
	case cur.work == workAbandoning || cur.head.Open():
		err = kernel.Errorf(graph.CodeApplyInProgress, "an apply of KG %s is half done: end it before the definitions move", a.id)
	default:
		held, err = s.loadLease(ctx, tx, a, lockShare, now)
	}
	if err == nil {
		err = held.holds(lease)
	}
	if err == nil && lease.Semantic < cur.head.AppliedSemanticVersion {
		err = kernel.Errorf(graph.CodeSemanticTooLow, "engine %d is below the applied %d", lease.Semantic, cur.head.AppliedSemanticVersion)
	}
	return cur, err
}

// acceptNow reads the record of the shape and what the KG writes with now in the transaction, and judges.
func acceptNow(ctx context.Context, tx *sql.Tx, a *kgAccess) (Acceptance, SchemaRecord, writing, error) {
	rec, ok, err := readRecord(ctx, tx, a.id)
	if err == nil && !ok {
		err = kernel.Errorf(kernel.CodeNotFound, "the KG %s has no storage schema", a.id)
	}
	var w writing
	if err == nil {
		w, err = writingNow(ctx, tx, a.id, a.cat.definition, a.model)
	}
	var out Acceptance
	if err == nil {
		out, err = acceptJudge(rec, w, a.model)
	}
	return out, rec, w, err
}

// acceptJudge is the judgement of an acceptance on the record of the shape, what the KG writes with and the server's model: the
// generator, a conflict, the order (the same or ahead is nothing to do), and for a server behind, a shape that holds its model and what
// of the shape the model has not.
func acceptJudge(rec SchemaRecord, w writing, m SchemaModel) (Acceptance, error) {
	plan, err := modelManifest(rec, m)
	if err != nil {
		return Acceptance{}, err
	}
	if rec.GeneratorVersion > pgschema.GeneratorVersion {
		return Acceptance{}, mismatch(ReasonGeneratorAhead, "the storage schema of the KG %s was made by a newer build (generator %d, this build has %d), "+
			"which this build cannot take back; restore the backup made before the upgrade, or use a build of that generator or a newer one",
			rec.KG, rec.GeneratorVersion, pgschema.GeneratorVersion)
	}
	rel, err := judge(rec, plan)
	if err != nil {
		return Acceptance{}, err
	}
	out := Acceptance{KG: rec.KG, From: AcceptSide{SetNo: w.SetNo, SetHash: w.SetHash, ModelHash: w.ModelHash},
		To: AcceptSide{SetNo: m.DefinitionSetNo, SetHash: m.definitionSet(), ModelHash: m.Registry.Hash(), Standard: m.standard()}}
	if w.recorded {
		out.From.Standard = w.standard
	}
	if acceptOrder(w, m, rel, rec.RegistryHash) != orderBehind {
		return out, nil
	}
	if err := pgschema.Covers(rec.Manifest, plan); err != nil {
		return Acceptance{}, mismatch(ReasonNotAdditive, "the storage schema of the KG %s has no place for the model the server holds (%s); an acceptance "+
			"does not add to the shape: hold a model the KG has a place for, or make the KG again", rec.KG, plainOf(err))
	}
	out.Behind, out.Leaving = true, leavingOf(rec.Manifest, plan)
	return out, nil
}

// acceptOrder is the order of the server against what the KG writes with for an acceptance: the order of the stores (orderBy), and
// with the same model the number of the set, which the lease judges (ADR-0142 decisions 11 and 12): a KG that writes with a set of a
// higher number and the same model refuses the server's lease, and the server is behind it.
func acceptOrder(w writing, m SchemaModel, rel pgschema.Relation, shapeModel string) order {
	o := orderBy(w, m, rel, shapeModel)
	if o == orderSame && w.SetHash != m.definitionSet() && w.SetNo > m.DefinitionSetNo {
		return orderBehind
	}
	return o
}

// leavingOf is what of each type of the shape the plan has not: the attributes of its document and of its table of volatile values,
// or the whole type.
func leavingOf(shape, plan pgschema.Manifest) []Leaving {
	known := map[int]map[int]bool{}
	for _, t := range plan.Types {
		attrs := map[int]bool{}
		for _, c := range append(append([]pgschema.Column(nil), t.Docs...), t.State...) {
			attrs[c.AttrNo] = true
		}
		known[t.TypeNo] = attrs
	}
	var out []Leaving
	for _, t := range shape.Types {
		attrs, ok := known[t.TypeNo]
		l := Leaving{TypeNo: t.TypeNo, Whole: !ok}
		for _, c := range t.Docs {
			if !attrs[c.AttrNo] {
				l.docs = append(l.docs, c.AttrNo)
			}
		}
		for _, c := range t.State {
			if !attrs[c.AttrNo] {
				l.state = append(l.state, c.AttrNo)
			}
		}
		if !l.Whole && len(l.docs)+len(l.state) == 0 {
			continue
		}
		l.Attrs = append(append([]int(nil), l.docs...), l.state...)
		sort.Ints(l.Attrs)
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TypeNo < out[j].TypeNo })
	return out
}

// countLeaving counts the objects of the type that have a value of a leaving attribute now (every object, for a whole type), in one
// statement of a reading transaction of the dry runs: the keys of the document, and the columns of the table of volatile values. A table
// of more rows than the limit (by the planner's estimate) is counted on a sample of its pages that holds about the limit of rows, and the
// number is scaled up.
func (s *Store) countLeaving(ctx context.Context, a *kgAccess, l *Leaving, limit float64) error {
	return a.sh.tx(ctx, pgconn.RoleDryRun, true, func(tx *sql.Tx) error {
		table := a.typeTable(l.TypeNo)
		var rows float64
		if err := tx.QueryRowContext(ctx, `SELECT GREATEST(reltuples, 0) FROM pg_class WHERE oid = $1::regclass`, table).Scan(&rows); err != nil {
			return dbErr(err, "read the size of the table of a type")
		}
		from, scale := table+" t", 1.0
		if rows > limit {
			pct := 100 * limit / rows
			from, scale, l.Estimated = table+" t TABLESAMPLE SYSTEM ("+strconv.FormatFloat(pct, 'f', 4, 64)+")", 100/pct, true
		}
		query, args := `SELECT count(*) FROM `+from, []any{}
		if !l.Whole {
			var conds []string
			if len(l.docs) > 0 {
				keys := make([]string, len(l.docs))
				for i, n := range l.docs {
					keys[i] = strconv.Itoa(n)
				}
				conds, args = append(conds, `t.doc ?| $1::text[]`), append(args, pq.Array(keys))
			}
			if len(l.state) > 0 {
				conds = append(conds, `EXISTS (SELECT 1 FROM `+a.t(pgschema.StateTable(l.TypeNo))+` v WHERE v.obj_no = t.obj_no AND (`+stateAny(l.state)+`))`)
			}
			query += ` WHERE ` + joinOr(conds)
		}
		var n int64
		if err := tx.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			return dbErr(err, "count the objects with a value the server's model has not")
		}
		l.Objects = int64(float64(n)*scale + 0.5)
		return nil
	})
}

// stateAny is the condition that one of the volatile attributes has a value.
func stateAny(attrs []int) string {
	conds := make([]string, len(attrs))
	for i, n := range attrs {
		conds[i] = `v.` + pgschema.QuoteIdent(pgschema.StateColumn(n)) + ` IS NOT NULL`
	}
	return joinOr(conds)
}

func joinOr(conds []string) string { return strings.Join(conds, " OR ") }

// acceptQuery makes the query schemas of the KG from the server's model, one name to a transaction (ADR-0126): the views no longer show
// what the server's model has not. A model without a query schema has none to make.
func (s *Store) acceptQuery(ctx context.Context, a *kgAccess, rec SchemaRecord) error {
	defer s.forget(a.id)
	var p pgschema.Plan
	err := a.sh.tx(ctx, RoleAPIRead, false, func(tx *sql.Tx) error {
		m, err := readToken(ctx, tx, a.model)
		if err != nil {
			return err
		}
		p, err = buildPlan(m, rec.KGNo)
		return err
	})
	if err != nil {
		return err
	}
	return s.makeQuerySchemas(ctx, a.sh, a.id, p, false)
}
