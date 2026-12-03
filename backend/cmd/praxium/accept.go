package main

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The acceptance (ADR-0142 decision 20, ADR-0164): a server taken back to a release before reads the KGs a newer build wrote at once
// and is refused its writes (server_behind); an operator takes a KG back to the definitions the server holds with one request,
// POST /v1/kgs/{kg}/definitions:accept, after a dry run that says what the next run leaves out of the rows of now. This is its port over
// the PostgreSQL store: the preview, the lease of the KG taken for a moment in the server's own name, the row of the record, the lease
// given back.

// acceptStore is the PostgreSQL store as an acceptance uses it.
type acceptStore interface {
	graph.Store
	PreviewAccept(ctx context.Context, kg graph.KGID) (pgstore.Acceptance, error)
	AcceptDefinitions(ctx context.Context, kg graph.KGID, lease graph.Lease, now time.Time) (pgstore.Acceptance, error)
}

// kgAccepter takes the KGs of a PostgreSQL store back to the definitions the server holds.
type kgAccepter struct {
	st    acceptStore
	held  *holder
	clock kernel.Clock
	log   *slog.Logger
	// owner is the name the lease of a KG is taken as: one of this server's own, so that no run's lease is taken for an acceptance.
	owner string
}

// acceptFor is the acceptance of the server, or nil for a store that keeps no record of the definitions of its KGs (memory, file).
func acceptFor(on servedStore, d wiring) httpapi.KGAcceptance {
	st, ok := on.store.(acceptStore)
	if !ok || on.held == nil {
		return nil
	}
	return kgAccepter{st: st, held: on.held, clock: d.clock, log: on.log, owner: d.ids.Next("accept")}
}

// AcceptKGDefinitions implements httpapi.KGAcceptance.
func (k kgAccepter) AcceptKGDefinitions(ctx context.Context, ref string, dryRun bool) (httpapi.KGAccepted, error) {
	kg, err := k.st.GetKG(ctx, ref)
	if err != nil {
		return httpapi.KGAccepted{}, err
	}
	seen, err := k.st.PreviewAccept(ctx, kg.ID)
	switch {
	case err != nil:
		return httpapi.KGAccepted{}, acceptRefusal(err)
	case !seen.Behind:
		return k.view(seen, httpapi.AcceptNothing), nil
	case dryRun:
		return k.view(seen, httpapi.AcceptWould), nil
	}
	lease, err := k.st.AcquireLease(ctx, graph.LeaseRequest{KG: kg.ID, Owner: k.owner, Semantic: ingestsvc.Semantic, TTL: followLeaseTTL, Now: k.clock.Now()})
	if err != nil {
		return httpapi.KGAccepted{}, acceptRefusal(err)
	}
	done, err := k.st.AcceptDefinitions(ctx, kg.ID, lease, k.clock.Now())
	if rerr := k.st.ReleaseLease(ctx, lease); rerr != nil {
		k.log.Warn("praxium could not give back the lease it took to accept the definitions of a KG", slog.String("kg", kg.ID.String()), slog.String("error", rerr.Error()))
	}
	if err != nil {
		return httpapi.KGAccepted{}, acceptRefusal(err)
	}
	outcome := httpapi.AcceptNothing // another server moved the KG meanwhile
	if done.Accepted {
		outcome, done.Leaving = httpapi.AcceptDone, seen.Leaving
		k.log.Info("praxium took a KG back to the definitions it holds", slog.String("kg", kg.ID.String()),
			slog.String("from", "D-"+strconv.FormatInt(done.From.SetNo, 10)), slog.String("to", "D-"+strconv.FormatInt(done.To.SetNo, 10)),
			slog.Int64("from_change_seq", done.FromSeq))
	}
	return k.view(done, outcome), nil
}

// view is the answer of the port: the sides, and what leaves with the names the server's model gives the types.
func (k kgAccepter) view(a pgstore.Acceptance, outcome string) httpapi.KGAccepted {
	out := httpapi.KGAccepted{KG: a.KG.String(), Outcome: outcome, From: sideOf(a.From), To: sideOf(a.To)}
	if outcome == httpapi.AcceptDone {
		out.FromSeq = a.FromSeq
	}
	reg := k.held.registry()
	for _, l := range a.Leaving {
		v := httpapi.KGLeaving{TypeNo: l.TypeNo, Attrs: l.Attrs, Whole: l.Whole, Objects: l.Objects, Estimated: l.Estimated}
		if t, ok := reg.ObjectTypeByNo(l.TypeNo); ok {
			v.Type = t.Name
		}
		out.Leaving = append(out.Leaving, v)
	}
	return out
}

// sideOf is a side of an acceptance in the words of the port.
func sideOf(s pgstore.AcceptSide) httpapi.KGDefinitionSide {
	out := httpapi.KGDefinitionSide{SetNo: s.SetNo, SetHash: s.SetHash.String(), ModelHash: s.ModelHash.String()}
	if s.Standard != (kernel.Hash{}) {
		out.Standard = s.Standard.String()
	}
	return out
}

// acceptStateError is a refusal for the state of the KG: its lease is held (a run or another server writes), an apply is half done, or
// it is being restored. The route answers it with conflict.state_not_allowed and the reason.
type acceptStateError struct {
	reason string
	err    error
}

func (e acceptStateError) Error() string       { return e.err.Error() }
func (e acceptStateError) Unwrap() error       { return e.err }
func (e acceptStateError) AcceptState() string { return e.reason }

// acceptStates are the codes of a state that does not allow an acceptance now, by their reason.
var acceptStates = map[kernel.Code]string{
	graph.CodeLeaseHeld:       "lease_held",
	graph.CodeLeaseLost:       "lease_held",
	graph.CodeApplyInProgress: "apply_in_progress",
	pgstore.CodeKGRestoring:   "restoring",
}

// acceptRefusal says a refusal for the state of the KG by its reason; any other error is as it is (a refusal of the storage keeps its
// reason, a KG that is not there its code).
func acceptRefusal(err error) error {
	if reason, ok := acceptStates[kernel.CodeOf(err)]; ok {
		return acceptStateError{reason: reason, err: err}
	}
	return err
}
