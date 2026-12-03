package main

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The steps of a following on the PostgreSQL store (ADR-0152): (다) is the adjustment of the start (AdjustOldSchemas, ADR-0149
// decision 11), and (마) moves a KG with AdoptDefinitions under its lease, taken for the move and given back at once.

// followStore is the PostgreSQL store as a following uses it.
type followStore interface {
	graph.Store
	graph.DefinitionCatalog
	AdjustOldSchemas(ctx context.Context) ([]pgstore.SchemaStartup, error)
	WriteRefusal(ctx context.Context, kg graph.KGID) error
}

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
// there is nothing to do (the KG writes with the set already).
func (p pgFollow) moveOne(ctx context.Context, next *held, kg graph.KG) (kgFollowed, bool) {
	left := func(reason string) (kgFollowed, bool) { return kgFollowed{kg: kg.ID, reason: reason}, true }
	refusal := p.st.WriteRefusal(ctx, kg.ID)
	reason := pgstore.MismatchReason(refusal)
	if refusal != nil && reason != pgstore.ReasonFollowPending {
		if reason == "" {
			return left(refusal.Error())
		}
		return left(reason + ": " + refusal.Error())
	}
	events, err := p.st.DefinitionEvents(ctx, kg.ID)
	if err != nil {
		return left(err.Error())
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
		return left(pgstore.ReasonServerBehind + ": the KG writes with D-" + strconv.FormatInt(last.SetNo, 10) + ", ahead of the definitions the server holds")
	}
	return p.moveUnderLease(ctx, req)
}

// moveUnderLease takes the lease of the KG, writes the move and gives the lease back. A lease that is held is a KG that a run writes to: it moves
// when the lease is free (follow_pending).
func (p pgFollow) moveUnderLease(ctx context.Context, req graph.AdoptRequest) (kgFollowed, bool) {
	out := kgFollowed{kg: req.KG}
	lease, err := p.st.AcquireLease(ctx, graph.LeaseRequest{KG: req.KG, Owner: p.owner, Semantic: ingestsvc.Semantic, TTL: followLeaseTTL, Now: p.clock.Now()})
	if err != nil {
		out.reason = pgstore.ReasonFollowPending + ": " + err.Error()
		return out, true
	}
	req.Lease, req.Now = lease, p.clock.Now()
	_, err = p.st.AdoptDefinitions(ctx, req)
	if rerr := p.st.ReleaseLease(ctx, lease); rerr != nil {
		p.log.Warn("praxium could not give back the lease it took to move a KG", slog.String("kg", req.KG.String()), slog.String("error", rerr.Error()))
	}
	if err != nil {
		out.reason = err.Error()
		if r := pgstore.MismatchReason(err); r != "" {
			out.reason = r + ": " + err.Error()
		}
		return out, true
	}
	out.moved = true
	return out, true
}

// followAtStart reads the head of the definitions, holds its bundle and brings the KGs of a PostgreSQL store to it, before the server
// does anything else (ADR-0152). A set that cannot be put together refuses the start, with what to do next; a model the plan does not
// serve is refused before a KG is touched.
func followAtStart(ctx context.Context, p serverPlan, d wiring, h *holder, store graph.Store, log *slog.Logger) error {
	f, err := newFollowing(p, d, h, store, log)
	if err != nil {
		return err
	}
	_, err = f.follow(ctx, true)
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
		f.kgs = pgFollow{st: fs, log: log, clock: d.clock, owner: d.ids.Next("follow")}
	}
	f.read = func(ctx context.Context) (*held, error) {
		next, err := r.read(ctx)
		if err == nil && p.admit != nil {
			err = p.admit(next.reg)
		}
		if err != nil {
			return nil, err
		}
		return next, nil
	}
	return f, nil
}
