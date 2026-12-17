package ingestsvc

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Signaler is a record of runs that can keep the mark that a source changed (the signal of a receiving webhook of the kind signal, ADR-0107).
type Signaler interface {
	Signal(ctx context.Context, sourceID string) error
}

// Signal marks that a source changed, for the entrance of the webhooks (hookin.SignalSink). It opens no run: the mark is kept for the state of the source
// (ADR-0107 decision 10). A record of runs that cannot keep it says so.
func (s *Service) Signal(ctx context.Context, sourceID string) error {
	st, ok := s.cfg.Store.(Signaler)
	if !ok {
		return kernel.Errorf(kernel.CodeUnsupported, "the record of the runs of this server cannot keep the signal of a source")
	}
	return st.Signal(ctx, sourceID)
}
