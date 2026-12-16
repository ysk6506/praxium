package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

// itemsApplied is what Apply of the fixtures says: whether a new set was made and the set the head is then.
type itemsApplied struct {
	Changed bool
	SetNo   int64
	SetHash string
	Items   []httpapi.ItemVerdict
}

// Apply is how the tests of this package store sources and mappings the way the server once stored them in one call: the change is stored as one new set by a one-shot proposal, all or none.
func (s *itemsDesk) Apply(ctx context.Context, in httpapi.ItemsInput, who httpapi.ItemsWho) (itemsApplied, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, unlock, err := s.lockedState()
	if err != nil {
		return itemsApplied{}, err
	}
	defer unlock()
	p, err := s.plan(ctx, st, in, true)
	if err != nil {
		return itemsApplied{}, err
	}
	if err := p.refusal(who); err != nil {
		return itemsApplied{}, err
	}
	res, err := proposeOnce(ctx, st, s.d.clock, oneShot{command: "definition-items apply", origin: definitions.OriginChange, actor: definitions.Actor{ID: who.ID},
		message: in.Message, changes: p.changes, check: setCheck{st: st}})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return itemsApplied{}, err
		}
		return itemsApplied{}, fmt.Errorf("the change was not stored: %w", err)
	}
	if res.changed && s.follow != nil {
		s.follow(ctx)
	}
	return s.applied(ctx, st, p, res)
}

// applied is the answer of a save: the set the head is, and for each item its id and the revision it has now.
func (s *itemsDesk) applied(ctx context.Context, st *modelState, p *itemPlan, res oneShotResult) (itemsApplied, error) {
	out := itemsApplied{Changed: res.changed, SetNo: res.set.No}
	hash, err := effectiveHash(st.std, res.set)
	if err != nil {
		return out, err
	}
	out.SetHash = hash.String()
	now, err := st.svc.SetItems(ctx, res.set.No)
	if err != nil {
		return out, err
	}
	byName := map[string]definitions.ResolvedItem{}
	for _, it := range now {
		byName[it.Kind+"/"+it.Name] = it
	}
	for _, v := range p.verdicts {
		if it, ok := byName[v.Kind+"/"+v.Name]; ok {
			v.ItemID, v.Revision, v.ContentHash = it.ItemID, it.RevNo, it.ContentHash
		}
		if !res.changed {
			v.Status = "unchanged"
		}
		out.Items = append(out.Items, v)
	}
	return out, nil
}
