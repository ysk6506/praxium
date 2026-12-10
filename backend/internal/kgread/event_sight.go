package kgread

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// ObserveSight is what a caller sees of the health and the metrics of a KG, for the events that tell of them (ADR-0224): the same sight the health and the
// metrics routes judge by (the scope of its grants in the KG). It says false when the server judges no health or the caller has no grant in the KG: an event of
// it is not for the caller, and nothing tells it that one was made.
func (s *Service) ObserveSight(ctx context.Context, subject access.Subject, kg string) (observe.Sight, bool) {
	if s.ReadyObserve() != nil {
		return observe.Sight{}, false
	}
	sc, p := s.ObserveScope(ctx, Request{Subject: subject, KG: kg})
	if p != nil {
		return observe.Sight{}, false
	}
	return s.Observe.Sight(ctx, sc), true
}
