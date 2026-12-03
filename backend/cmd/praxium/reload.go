package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The following of the head of the definitions while a server runs (ADR-0162): every period (-definitions-poll) and when a reload is
// asked over REST, and what the server says of it (GET /v1/definitions-status and the readiness probe).

// defaultDefinitionsPoll is how often a server looks whether the head of the definitions changed (ADR-0142 decision 15).
const defaultDefinitionsPoll = 10 * time.Second

// definitionsDesk is the following of a server as the REST routes ask it (httpapi.DefinitionsService).
type definitionsDesk struct {
	f *following
	h *holder
	// folder says the server reads the definitions of a data folder; without one it holds the standard model and has nothing to follow.
	folder bool
}

var _ httpapi.DefinitionsService = definitionsDesk{}

// Reload follows the head now, read after the call came even when its mark did not change, and gives the status after it. A head that
// cannot be used is not an error of the call: the status says why it is not held.
func (d definitionsDesk) Reload(ctx context.Context) (httpapi.DefinitionsStatus, error) {
	if d.folder {
		if _, err := d.f.followAfter(ctx, true); err != nil && ctx.Err() != nil {
			return httpapi.DefinitionsStatus{}, ctx.Err()
		}
	}
	return d.Status(ctx)
}

// Status is what the server holds, what its followings learned and, read now, the set each KG writes with.
func (d definitionsDesk) Status(ctx context.Context) (httpapi.DefinitionsStatus, error) {
	st, cur := d.f.state(), d.h.now()
	out := httpapi.DefinitionsStatus{Store: "none", Held: setRef(cur.setNo, cur.setHash.String()), KGs: []httpapi.KGDefinitions{}, CheckedAt: st.at}
	if d.folder {
		out.Store = "file"
	}
	if st.hasHead {
		head := setRef(st.head.setNo, st.head.setHash.String())
		out.Head = &head
	}
	if st.failure != nil {
		out.Failure = failureOf(st.failure)
	}
	if d.f.pg == nil {
		return out, nil
	}
	kgs, err := d.f.pg.kgStates(ctx, cur)
	out.KGs = kgs
	return out, err
}

// Summary is what the readiness probe says: the set held, whether it is the head read last, and how many KGs were left on another set.
func (d definitionsDesk) Summary() httpapi.DefinitionsSummary {
	st, cur := d.f.state(), d.h.now()
	return httpapi.DefinitionsSummary{HeldNo: cur.setNo, HeadFollowed: st.failure == nil, KGsNotFollowed: len(st.left)}
}

func setRef(no int64, hash string) httpapi.DefinitionSetRef {
	return httpapi.DefinitionSetRef{No: no, Hash: hash}
}

// failureOf is why a head is not held, in the words of the status: a set that cannot be used, or KGs that keep the set held.
func failureOf(err error) *httpapi.DefinitionsFailure {
	if errors.Is(err, errKGsNotAdded) {
		return &httpapi.DefinitionsFailure{Code: "kgs_not_added", Message: errText(err) + "; GET /v1/definitions-status and the start log say which KG and why"}
	}
	return &httpapi.DefinitionsFailure{Code: "definitions_unusable", Message: errText(err) + "; the server keeps the set it holds until a corrected set is merged"}
}

// kgStates is the set each KG writes with, in the order of the ids, and where it stands against the set held: the judgement of a write of
// the store, and else the number of the sets.
func (p pgFollow) kgStates(ctx context.Context, cur *held) ([]httpapi.KGDefinitions, error) {
	kgs, err := p.st.ListKGs(ctx)
	if err != nil {
		return nil, err
	}
	sort.Slice(kgs, func(i, j int) bool { return kgs[i].ID.String() < kgs[j].ID.String() })
	out := make([]httpapi.KGDefinitions, 0, len(kgs))
	for _, kg := range kgs {
		k := httpapi.KGDefinitions{KG: kg.ID.String(), Name: kg.Name, Applied: setRef(0, kg.DefinitionSetHash.String())}
		events, err := p.st.DefinitionEvents(ctx, kg.ID)
		if err != nil {
			k.State, k.Reason = "unavailable", errText(err)
			out = append(out, k)
			continue
		}
		if n := len(events); n > 0 {
			k.Applied, k.FromSeq = setRef(events[n-1].SetNo, events[n-1].SetHash.String()), events[n-1].FromSeq
		}
		k.State, k.Reason = p.stateOf(ctx, kg.ID, k.Applied, cur)
		out = append(out, k)
	}
	return out, nil
}

// stateOf is where a KG that writes with the set applied stands against the set held.
func (p pgFollow) stateOf(ctx context.Context, kg graph.KGID, applied httpapi.DefinitionSetRef, cur *held) (string, string) {
	refusal := p.st.WriteRefusal(ctx, kg)
	if reason := pgstore.MismatchReason(refusal); reason != "" {
		return reason, errText(refusal)
	}
	switch {
	case refusal != nil:
		return "unavailable", errText(refusal)
	case applied.Hash == cur.setHash.String():
		return "followed", ""
	case applied.No > cur.setNo:
		return pgstore.ReasonServerBehind, fmt.Sprintf("the KG writes with D-%d, ahead of the definitions the server holds (D-%d); reads go on and this server "+
			"does not write to it", applied.No, cur.setNo)
	}
	return pgstore.ReasonFollowPending, fmt.Sprintf("the KG writes with D-%d and moves to D-%d once its lease is free and no run of another set is at work on it",
		applied.No, cur.setNo)
}

// startPolling follows the head every period of a PostgreSQL server that reads a data folder (ADR-0162), from now until the function it
// gives is called, which waits for a following that runs. A period of 0, a server without a folder or another store, and a wiring without
// ticks (the tests that do not tick) follow only when a reload is asked.
func startPolling(ctx context.Context, p serverPlan, d wiring, f *following, log *slog.Logger) func() {
	every := p.opts.definitionsPoll
	if every <= 0 || d.ticks == nil || f == nil || f.pg == nil || modelFolder(p.opts) == "" {
		return func() {}
	}
	ticks, stopTicks := d.ticks(every)
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		pollDefinitions(ctx, f, ticks, log)
	}()
	return func() {
		cancel()
		<-done
		stopTicks()
	}
}

// pollDefinitions follows the head at every tick until ctx ends. It says when the server holds another set, and once when a head cannot be
// held (a head whose mark does not change is not read again, but once in markSafetyEvery, and gives the same answer).
func pollDefinitions(ctx context.Context, f *following, ticks <-chan time.Time, log *slog.Logger) {
	said := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
		out, _ := f.follow(ctx, false) // an error is a head that cannot be used, which the state says
		if out.swapped {
			log.Info("praxium holds the definitions of the head", slog.Int64("definitions", out.setNo))
		}
		if ctx.Err() != nil {
			continue // the server goes down: a following it cut short is no failure to say
		}
		if st := f.state(); st.failure != nil && errText(st.failure) != said {
			said = errText(st.failure)
			log.Warn("praxium keeps the definitions it holds", slog.String("reason", said))
		} else if st.failure == nil {
			said = ""
		}
	}
}
