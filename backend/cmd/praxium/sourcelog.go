package main

import (
	"log/slog"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The log of what the readers of the sources tell (ADR-0261). An adapter writes no log of its own, it tells an Observer and the one who runs it decides what
// is worth a line (ingest/observe.go). A request and its answer are too many to log, and what explains why a run was slow is a source that asked its reader to
// slow down: that is the one thing logged here. The event holds where it happened (the source, the dataset, the host and the port), the status and a fixed
// phrase, and nothing a source gave, so a line holds no secret and no value.

// rateLog logs the events that say a source asked a read to slow down.
type rateLog struct{ lg *slog.Logger }

// Observe logs a read whose rate the source reduced.
func (l rateLog) Observe(e ingest.Event) {
	if e.Kind != ingest.EventRateReduced {
		return
	}
	l.lg.Warn("praxium source asked a read to slow down, so the rest of the read goes slower", slog.String("event", string(e.Kind)), slog.String("source", e.Source),
		slog.String("dataset", e.Dataset), slog.String("host", e.Host), slog.Int("port", e.Port), slog.Int("status", e.Status))
}

// observer is what the readers of this kit tell, or nil when the kit has no log.
func (k *sourceKit) observer() ingest.Observer {
	if k.log == nil {
		return nil
	}
	return rateLog{lg: k.log}
}
