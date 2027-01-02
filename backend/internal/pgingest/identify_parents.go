package pgingest

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The parent of a key in a run that may move records between objects (ADR-0266 decision 2: the records with the shorter chain of ancestors go first). The index says
// where the key of a parent stood before the run. A record under a parent whose own records are still to be bound would take that object, and keep it though the parent
// goes to another one by the same round: the children of two parents that become one would stay two, and which of them do would depend on the order the sources were read
// in. So a round first notes the objects that have a record of the run that is not bound yet (xkUnbound), and a line of the index on one of them is not taken for a
// parent: the record under it waits for the next round, which finds the parent by the key the round bound, or by the line when the object kept it.
//
// The records under a parent that moves may not be in the run at all: a record of the parent may move without any set of keys saying so beforehand (two records that
// join two parents by a key neither gave, and that no parent record gives either). So a round that bound a pair to another object than the one it stood on, or left it,
// marks both parents (xkObjNew, identify_scope.go), and what stands under them joins the run before the next round: only a parent whose records did move widens the run.
//
// A run moves no record when the sets of keys its records changed reach no object that has something else, nothing was added to its range and no decision is due: then no round waits, and no round does more
// than it did (Moves, Widened, Lost, Full and the due decisions are what says otherwise).

// identParents is the part of the place of the identification that says where the rounds are with parents that move.
type identParents struct {
	// Moves says that the keys a record of the run changed reach an object that has something besides that record, so records may move between objects, and NoWait that the
	// rounds no longer wait for a parent to be bound.
	Moves  bool `json:"moves,omitempty"`
	NoWait bool `json:"no_wait,omitempty"`
	// Resume is the round to go on with once the keys of the records added after a round are made, 0 when none were, and Moved how many parents the round marked as
	// having a key that went to another object.
	Resume int `json:"resume,omitempty"`
	Moved  int `json:"moved,omitempty"`
	// Disputed says that the run found a key that is nobody's.
	Disputed bool `json:"disputed,omitempty"`
}

// mayMove says that the run may move records of parents: the KG keeps something, keys have parents, and something about the records or the decisions changed.
func (r *identRun) mayMove() bool {
	st := r.st
	return st.Stored == storedSome && r.hasContexts() && (st.Full || st.Moves || st.Widened > 0 || st.Lost > 0 || len(st.Due)+len(st.Withdrawn) > 0)
}

// waits says that the rounds of the run wait for the parents to be bound.
func (r *identRun) waits() bool {
	return !r.st.NoWait && r.mayMove()
}

// beginRound places the run at the start of a round: at the notes of the objects whose records are to be bound when the round waits for parents, else at its slots.
func (r *identRun) beginRound(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	st.Phase, st.Cur = phaseSlot, 0
	if _, err := r.hasStored(ctx, tx); err != nil {
		return err
	}
	if r.waits() {
		st.Phase = phaseWait
	}
	return nil
}

// unboundSQL notes, for the records of the range ($1, $2], the objects of a type that may be a parent that a record stands on by a feed that makes objects and that has
// not been bound or left in the run. A record that takes no part in the identification (closed, let go of) or that gives no key is never bound, and holds nothing.
const unboundSQL = "WITH {feeds}, p AS MATERIALIZED (SELECT c.rid, c.src_no, c.dataset_no, c.key FROM {rec} c WHERE c.rid > $1 AND c.rid <= $2 AND NOT {OUT}) " +
	"INSERT INTO {xkey} (kind, key_no, key_hash) SELECT DISTINCT {XU}::smallint, x.target_no, ''::bytea FROM p CROSS JOIN LATERAL (SELECT y.def_no, y.target_no FROM {rref} y " +
	"WHERE y.src_no = p.src_no AND y.dataset_no = p.dataset_no AND y.key = p.key AND y.role = {IDENT} AND y.target_no IS NOT NULL OFFSET 0) x " +
	"JOIN feeds f ON f.src_no = p.src_no AND f.feed_no = x.def_no AND f.creates " +
	"CROSS JOIN LATERAL (SELECT 1 FROM {obj} a WHERE a.obj_no = x.target_no AND a.type_no = ANY({parents}) LIMIT 1) a " +
	"CROSS JOIN LATERAL (SELECT 1 FROM {key} k WHERE k.rid = p.rid AND k.feed_no = x.def_no AND NOT k.held LIMIT 1) k " +
	"LEFT JOIN LATERAL (SELECT 1 AS hit FROM {bind} b WHERE b.rid = p.rid AND b.feed_no = x.def_no LIMIT 1) hb ON true " +
	"LEFT JOIN LATERAL (SELECT 1 AS hit FROM {ref} z WHERE z.rid = p.rid AND z.def_no = x.def_no AND z.role = {IDENT} LIMIT 1) hr ON true " +
	"WHERE hb.hit IS NULL AND hr.hit IS NULL ON CONFLICT DO NOTHING"

// wait is a unit that notes, for a range of the records of the run, the objects a parent is not taken from in this round. The first unit takes away the notes of the
// round before.
func (r *identRun) wait(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	if st.Cur == 0 {
		if _, err := r.exec(ctx, tx, "take away the notes of the round before", r.q("DELETE FROM {xkey} WHERE kind = "+expNum(xkUnbound))); err != nil {
			return err
		}
		if err := r.analyze(ctx, tx, pgschema.TableCalcBind, pgschema.TableCalcRef); err != nil {
			return err
		}
	}
	hi := st.Cur + int64(st.Size)
	query := r.q(strings.NewReplacer("{OUT}", notIdentified("c"), "{XU}", expNum(xkUnbound), "{IDENT}", roleIdent, "{parents}", r.parentTypeSQL()).Replace(unboundSQL))
	if _, err := r.exec(ctx, tx, "note the objects whose records are to be bound", query, st.Cur, hi); err != nil {
		return err
	}
	st.Cur = hi
	if st.Cur < st.MaxRid {
		return nil
	}
	st.Phase, st.Cur = phaseSlot, 0
	return r.analyze(ctx, tx, pgschema.TableCalcXKey)
}

// slotChainSQL is chainSQL for the slots of a round: in a round that waits, a parent is not taken from a line of an object that is noted, and in a run that found a key
// to be nobody's no parent is taken from the line of such a key, which the run takes away.
func (r *identRun) slotChainSQL() string {
	more := ""
	if r.waits() {
		more = " AND (SELECT true FROM {xkey} w WHERE w.kind = " + expNum(xkUnbound) + " AND w.key_no = o.obj_no LIMIT 1) IS NULL"
	}
	if r.st.Disputed {
		more += " AND (SELECT true FROM {dropped} x WHERE x.type_no = o.type_no AND x.ctx_no = o.ctx_no AND x.sig_hash = o.sig_hash AND x.round_no = " + strconv.Itoa(disputedRound) + " LIMIT 1) IS NULL"
	}
	if more == "" {
		return chainSQL(r.branches())
	}
	return chainBy(func(typ, ctx, sig string) string { return standingIf(typ, ctx, sig, more) }, r.branches())
}

// movedParentsSQL marks, of the groups of a unit, the parents a key of the round moves between: the object that the line of the index gives for the key and the object of
// the group, when they differ, each with something under it by the parent of a key or by a link of a context. An object the range reached already has what stands under
// it in the run.
const movedParentsSQL = "mv AS (SELECT DISTINCT v.no FROM ps s" + groupOf + " CROSS JOIN LATERAL (SELECT k.obj_no FROM {okey} k WHERE k.type_no = s.type_no AND k.ctx_no = s.ctx_no " +
	"AND k.sig_hash = s.sig_hash LIMIT 1) k CROSS JOIN LATERAL (VALUES (k.obj_no), (g.obj_no)) v(no) WHERE s.type_no = ANY({parents}) AND g.obj_no IS NOT NULL AND k.obj_no <> g.obj_no) " +
	"INSERT INTO {xkey} (kind, key_no, key_hash) SELECT {XOBJ}::smallint, m.no, ''::bytea FROM mv m " +
	"WHERE (SELECT true FROM {xkey} g WHERE g.kind = ANY('{{XOBJ},{XOBJT},{XOBJD}}'::smallint[]) AND g.key_no = m.no LIMIT 1) IS NULL AND {UNDER} ON CONFLICT DO NOTHING"

// movedSteps are the statements of a unit that decides groups by which the parents whose keys move are marked; none in a run that moves no record.
func (r *identRun) movedSteps(pl string) []unitStep {
	if !r.mayMove() || r.st.Round >= r.st.Rounds {
		return nil
	}
	query := strings.NewReplacer("{UNDER}", standsUnderSQL).Replace("WITH " + pl + ", " + movedParentsSQL)
	query = strings.NewReplacer("{XOBJ}", expNum(xkObjNew), "{XOBJT}", expNum(xkObjNew+1), "{XOBJD}", expNum(xkObjNew+2), "{parents}", r.parentTypeSQL(),
		"{ctxtypes}", r.contextTypeSQL(), "{ctxlinks}", r.contextLinkSQL(), "{rkey}", r.t(pgschema.TableRecordKey), "{link}", r.t(pgschema.TableLink)).Replace(query)
	return []unitStep{{what: "mark the parents whose keys move", query: query, to: []*int{&r.st.Moved}}}
}

// standsUnderSQL says that something stands under the object m.no, by the parent of a key or by a link of a context.
const standsUnderSQL = "COALESCE((SELECT true FROM unnest({ctxtypes}) t(type_no) CROSS JOIN LATERAL (SELECT 1 FROM {rkey} x WHERE x.type_no = t.type_no AND x.ctx_no = m.no LIMIT 1) h LIMIT 1), " +
	"(SELECT true FROM {link} e WHERE e.dst = m.no AND e.type_no = ANY({ctxlinks}) LIMIT 1), false)"

// endRound closes a round: when it moved a key of a parent, what stands under the parents joins the run before the next one.
func (r *identRun) endRound(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	if st.Moved == 0 {
		return r.nextRound(ctx, tx)
	}
	st.Phase, st.Wide, st.Cur2, st.Measured, st.Moved = phaseMoved, st.MaxRid, 0, false, 0
	return nil
}

// moved is a unit that adds the records under the parents a round moved (the units of the range, identify_scope.go). When it added records their keys are made next,
// and the rounds go on after them.
func (r *identRun) moved(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	if more, err := r.widen(ctx, tx); more || err != nil {
		return err
	}
	if more, err := r.reach(ctx, tx); more || err != nil {
		return err
	}
	last, err := r.scanInt(ctx, tx, "read the last record", "SELECT max(rid) FROM "+r.t(pgschema.TableCalcRecord))
	if err != nil {
		return err
	}
	if last <= st.MaxRid {
		return r.nextRound(ctx, tx)
	}
	st.Resume, st.Phase, st.Cur, st.MaxRid = st.Round+1, phaseRebuild, st.MaxRid, last
	return r.analyze(ctx, tx, pgschema.TableCalcRecord)
}

// resume goes on with the rounds after the keys of the records added after a round are made.
func (r *identRun) resume(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	st.Round, st.Resume = st.Resume-1, 0
	if err := r.analyze(ctx, tx, pgschema.TableCalcRecord, pgschema.TableCalcKey, pgschema.TableCalcEnd, pgschema.TableCalcClaim); err != nil {
		return err
	}
	return r.nextRound(ctx, tx)
}
