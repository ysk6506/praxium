package main

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The steps of a following on the PostgreSQL store (ADR-0152): (다) is the adjustment of the start (AdjustOldSchemas, ADR-0149
// decision 11), and (마) moves a KG with AdoptDefinitions under its lease, taken for the move and given back at once. A run brings its
// KG to its own set with the same move, after the physical addition of that one KG when its shape has no place for the model yet
// (ADR-0156).

// followStore is the PostgreSQL store as a following uses it.
type followStore interface {
	graph.Store
	graph.DefinitionCatalog
	AdjustOldSchemas(ctx context.Context) ([]pgstore.SchemaStartup, error)
	WriteRefusal(ctx context.Context, kg graph.KGID) error
	ExtendStorageSchema(ctx context.Context, kg graph.KGID, m pgstore.SchemaModel) (pgstore.SchemaRecord, error)
	ForgetAccesses()
}

// runGuard gives a run of the KG that keeps it from moving to the definition set given (its number and effective hash), or 0 (ingestsvc.RunBeforeMoveTo): the definitions of a KG
// do not move while a run in flight reads by another set of a number that is not above it, since it applies with its own (ADR-0156, ADR-0260).
type runGuard func(ctx context.Context, kg graph.KGID, set kernel.Hash, setNo int64) (int64, error)

// followLeaseTTL is how long the lease a move takes lasts: the move is one transaction, and a server that dies in the middle keeps the
// runs from the KG this long at most.
const followLeaseTTL = 30 * time.Second

// pgFollow is the following of the KGs of a PostgreSQL store.
type pgFollow struct {
	st    followStore
	log   *slog.Logger
	clock kernel.Clock
	// owner is the name the moves hold the lease of a KG as: one of this server's own, so that no run's lease is taken for one.
	owner string
	// runs is the guard of the runs of the KGs once a record of runs is open (the service of the runs, the command line); nil or empty
	// asks nothing (a server's start, before the record is open: the runs a server left are taken over with the set it holds then).
	runs *atomic.Pointer[runGuard]
}

// addShapes is the physical addition of every KG: the adjustment of the start, with its log lines.
func (p pgFollow) addShapes(ctx context.Context, _ *held) ([]kgFollowed, error) {
	done, err := adjustSchemasSaid(ctx, p.st, p.log)
	out := make([]kgFollowed, 0, len(done))
	for _, d := range done {
		out = append(out, kgFollowed{kg: d.KG, adjusted: d.Adjusted, reason: d.Reason, notAdditive: d.NotAdditive})
	}
	return out, err
}

// moveDefinitions moves every KG that was not left to the set of next, in the order of the ids, and says what it did with each.
func (p pgFollow) moveDefinitions(ctx context.Context, next *held, left map[graph.KGID]bool) []kgFollowed {
	kgs, err := p.st.ListKGs(ctx)
	if err != nil {
		p.log.Warn("praxium could not list the KGs to move them to the definitions it holds", slog.String("error", err.Error()))
		return nil
	}
	sort.Slice(kgs, func(i, j int) bool { return kgs[i].ID.String() < kgs[j].ID.String() })
	var out []kgFollowed
	for _, kg := range kgs {
		if left[kg.ID] {
			continue
		}
		r, did := p.moveOne(ctx, next, kg)
		if !did {
			continue
		}
		out = append(out, r)
		if r.moved {
			p.log.Info("praxium moved a KG to the definitions it holds", slog.String("kg", kg.ID.String()), slog.String("definitions", "D-"+strconv.FormatInt(next.setNo, 10)))
			continue
		}
		p.log.Info("praxium left the definitions a KG writes with as they are", slog.String("kg", kg.ID.String()), slog.String("reason", r.reason))
	}
	return out
}

// moveOne moves one KG when the server is ahead of the definitions it writes with and its shape holds the model; did is false when
// there is nothing to do (the KG writes with the set already). A KG that a run that is not over reads by another set is left with
// follow_pending: it moves once that run is over (ADR-0156).
func (p pgFollow) moveOne(ctx context.Context, next *held, kg graph.KG) (kgFollowed, bool) {
	left := func(code, text string) (kgFollowed, bool) { return leftFor(kg.ID, code, text), true }
	refusal := p.st.WriteRefusal(ctx, kg.ID)
	reason := pgstore.MismatchReason(refusal)
	if refusal != nil && reason != pgstore.ReasonFollowPending {
		return left(reason, refusal.Error())
	}
	events, err := p.st.DefinitionEvents(ctx, kg.ID)
	if err != nil {
		return left("", err.Error())
	}
	var last graph.DefinitionEvent
	has := len(events) > 0
	if has {
		last = events[len(events)-1]
	}
	req := graph.AdoptRequest{KG: kg.ID, SetNo: next.setNo, SetHash: next.setHash, ModelHash: next.reg.Hash(), Cause: graph.DefinitionsFollow}
	if !req.Changes(last, has, kg.DefinitionSetHash) {
		return kgFollowed{}, false
	}
	if has && last.SetNo > next.setNo {
		return left(pgstore.ReasonServerBehind, "the KG writes with D-"+strconv.FormatInt(last.SetNo, 10)+", ahead of the definitions the server holds")
	}
	if run, err := p.runOfOtherSet(ctx, kg.ID, next.setHash, next.setNo); err != nil || run != 0 {
		if err != nil {
			return left("", err.Error())
		}
		return left(pgstore.ReasonFollowPending, "the run "+strconv.FormatInt(run, 10)+" of the KG reads by other definitions and is not over; the KG moves once it is")
	}
	return p.moveUnderLease(ctx, req)
}

// leftFor is a KG left as it is for the reason code (a reason of the store, or "" for another error) and the words.
func leftFor(kg graph.KGID, code, text string) kgFollowed {
	reason := text
	if code != "" {
		reason = code + ": " + text
	}
	return kgFollowed{kg: kg, reason: reason, code: code}
}

// runOfOtherSet asks the guard of the runs, when there is one.
func (p pgFollow) runOfOtherSet(ctx context.Context, kg graph.KGID, set kernel.Hash, setNo int64) (int64, error) {
	if p.runs == nil {
		return 0, nil
	}
	g := p.runs.Load()
	if g == nil {
		return 0, nil
	}
	return (*g)(ctx, kg, set, setNo)
}

// bringKG brings one KG to the set of a run (ADR-0156) as settleKG does. The error says why it did not, in the codes the service of the
// runs reads (ingestsvc.HeldSources): graph.CodeLeaseHeld when the KG cannot move yet, ingest.CodeKGDefinitionsAhead when it writes with a
// set ahead of the run's, and ingest.CodeKGDefinitionsNotMoved otherwise.
func (p pgFollow) bringKG(ctx context.Context, next *held, id graph.KGID) error {
	kg, err := p.st.GetKG(ctx, id.String())
	if err != nil {
		return err
	}
	r, did := p.settleKG(ctx, next, kg)
	at := "D-" + strconv.FormatInt(next.setNo, 10)
	switch {
	case !did || r.moved:
		return nil
	case r.code == pgstore.ReasonServerBehind:
		return kernel.Errorf(ingest.CodeKGDefinitionsAhead, "KG %s writes with definitions ahead of %s, the ones the run reads by (%s); run it with the definitions "+
			"the KG writes with (a server that holds them, or praxium ingest run -data-dir with their folder)", id, at, r.reason)
	case r.code == pgstore.ReasonFollowPending:
		return kernel.Errorf(graph.CodeLeaseHeld, "KG %s cannot move to %s yet (%s)", id, at, r.reason)
	}
	return kernel.Errorf(ingest.CodeKGDefinitionsNotMoved, "KG %s cannot move to %s, the definitions the run reads by (%s)", id, at, r.reason)
}

// settleKG brings one KG to the set of next: the physical addition of that KG when the server may be ahead of it (a shape that already
// holds the model is left as it is), then the move of a following; did is false when the KG writes with the set already. The judgement of
// a write may be open while the shape has no place for the model yet: a KG that writes with the set of a run that is not over is judged
// by the model of that set (holder.models, ADR-0162).
func (p pgFollow) settleKG(ctx context.Context, next *held, kg graph.KG) (kgFollowed, bool) {
	refusal := p.st.WriteRefusal(ctx, kg.ID)
	switch {
	case refusal != nil && pgstore.MismatchReason(refusal) != pgstore.ReasonFollowPending:
		return p.moveOne(ctx, next, kg) // it leaves the KG with the reason
	case refusal == nil && kg.DefinitionSetHash == next.setHash:
		return kgFollowed{}, false
	}
	if _, err := p.st.ExtendStorageSchema(ctx, kg.ID, next.store); err != nil {
		p.log.Warn("praxium could not add the model of the definitions to the storage schema of a KG", slog.String("kg", kg.ID.String()), slog.String("error", err.Error()))
	}
	return p.moveOne(ctx, next, kg)
}

// settleOne settles the KG of the id, or says why it could not be read (ADR-0162: the following that tries the KGs it left).
func (p pgFollow) settleOne(ctx context.Context, next *held, id graph.KGID) (kgFollowed, bool) {
	kg, err := p.st.GetKG(ctx, id.String())
	if err != nil {
		return leftFor(id, "", err.Error()), true
	}
	return p.settleKG(ctx, next, kg)
}

// moveUnderLease takes the lease of the KG, writes the move and gives the lease back. A lease that is held is a KG that a run writes to: it moves
// when the lease is free (follow_pending).
func (p pgFollow) moveUnderLease(ctx context.Context, req graph.AdoptRequest) (kgFollowed, bool) {
	lease, err := p.st.AcquireLease(ctx, graph.LeaseRequest{KG: req.KG, Owner: p.owner, Semantic: ingestsvc.Semantic, TTL: followLeaseTTL, Now: p.clock.Now()})
	if err != nil {
		return leftFor(req.KG, pgstore.ReasonFollowPending, err.Error()), true
	}
	req.Lease, req.Now = lease, p.clock.Now()
	_, err = p.st.AdoptDefinitions(ctx, req)
	if rerr := p.st.ReleaseLease(ctx, lease); rerr != nil {
		p.log.Warn("praxium could not give back the lease it took to move a KG", slog.String("kg", req.KG.String()), slog.String("error", rerr.Error()))
	}
	if err != nil {
		return leftFor(req.KG, pgstore.MismatchReason(err), err.Error()), true
	}
	return kgFollowed{kg: req.KG, moved: true}, true
}

// followAtStart reads the head of the definitions, holds its bundle and brings the KGs of a PostgreSQL store to it, before the server
// does anything else (ADR-0152), and gives the following, which the runs of the server call again (ADR-0156). A set that cannot be put
// together refuses the start, with what to do next.
func followAtStart(ctx context.Context, p serverPlan, d wiring, h *holder, store graph.Store, log *slog.Logger) (*following, error) {
	f, err := newFollowing(p, d, h, store, log)
	if err != nil {
		return nil, err
	}
	return f, f.start(ctx)
}

// start is the following of the start: a set that cannot be put together is refused with what to do next.
func (f *following) start(ctx context.Context) error {
	_, err := f.follow(ctx, true)
	var he *heldError
	if errors.As(err, &he) {
		return he.atStart()
	}
	return err
}

// newFollowing is the following of a server: of the folder of its definitions, over its store. Only a PostgreSQL store has KGs with a
// physical shape to bring to the set.
func newFollowing(p serverPlan, d wiring, h *holder, store graph.Store, log *slog.Logger) (*following, error) {
	r := heldReader{dir: modelFolder(p.opts), d: d.deps}
	f := &following{h: h}
	if fs, ok := store.(followStore); ok {
		r.base = d.pgModels
		if r.base == nil {
			var err error
			if r.base, err = pgstore.StandardModels(true); err != nil {
				return nil, err
			}
		}
		f.pg = &pgFollow{st: fs, log: log, clock: d.clock, owner: d.ids.Next("follow"), runs: &atomic.Pointer[runGuard]{}}
		f.kgs = *f.pg
		h.forget = fs.ForgetAccesses
	}
	f.read, f.mark, f.clock = r.read, headMarkOf(r.dir), d.clock
	return f, nil
}

// headMarkOf reads the mark of the head of the definitions of the folder without reading the head (ADR-0162). A server without a folder
// has one set that never changes, so its mark does not either.
func headMarkOf(dir string) func(ctx context.Context) (string, error) {
	return func(context.Context) (string, error) {
		if dir == "" {
			return "no folder", nil
		}
		disk, err := openDefinitionsDisk(dir, true)
		if err != nil {
			return "", err
		}
		return definitionsfile.HeadMark(disk)
	}
}

// guardRuns gives the following the guard of the runs of the KGs (ADR-0156); a following of a store without a physical shape has no
// moves to guard.
func (f *following) guardRuns(g runGuard) {
	if f.pg != nil {
		f.pg.runs.Store(&g)
	}
}
