package main

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kafkasource"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The consumers of the Kafka sources of a server started with -source-ingestion (ADR-0231): the manager of the package kafkasource reads the topics of the sources
// of the adapter kafka all the time, and hands what it reads to the stream of the service of the runs through the same entrance the route of the changes has.

// kafkaKG is the KG the events of a Kafka source go into: the one the HTTP entrance of the stream uses (ADR-0227).
const kafkaKG = "main"

// kafkaHolder is the manager the status of a source and the health are read from; the manager is put in when the service of the runs is made, which is after the
// parts that read it.
type kafkaHolder struct {
	m atomic.Pointer[kafkasource.Manager]
}

func (h *kafkaHolder) status(source string) (ingest.KafkaStatus, bool) {
	if h == nil {
		return ingest.KafkaStatus{}, false
	}
	if m := h.m.Load(); m != nil {
		return m.Status(source)
	}
	return ingest.KafkaStatus{}, false
}

// brokerSink is the entrance of the stream for the consumers: a full buffer and a source that is stopped are told to the consumer in its own words.
type brokerSink struct{ svc *ingestsvc.Service }

func (b brokerSink) Push(ctx context.Context, source string, events []ingest.ChangeEvent) error {
	for start := 0; start < len(events); start += ingestsvc.MaxStreamPush {
		end := min(start+ingestsvc.MaxStreamPush, len(events))
		if _, err := b.svc.PushBrokerEvents(ctx, kafkaKG, source, events[start:end]); err != nil {
			var full *ingestsvc.StreamFullError
			switch {
			case errors.As(err, &full):
				return &kafkasource.FullError{RetryAfter: full.RetryAfter}
			case kernel.CodeOf(err) == ingestsvc.CodeSourceDisabled, kernel.CodeOf(err) == ingestsvc.CodePushClosed,
				kernel.CodeOf(err) == ingestsvc.CodeStreamUnsupported, kernel.CodeOf(err) == ingestsvc.CodeServiceClosed:
				return kafkasource.ErrStopped
			}
			return err
		}
	}
	return nil
}

// startKafka starts the consumers. A source that is disabled or on hold has none: a hold stops the use of the secrets of the source, so its consumer leaves the
// broker (the position it committed stays). The function it gives ends them.
func startKafka(ctx context.Context, kit *sourceKit, svc *ingestsvc.Service, on servedStore, hold func(string) bool, clock kernel.Clock) func() {
	cfg := kafkasource.Config{
		Sources: func(ctx context.Context) ([]ingest.Source, error) {
			all, err := kit.Defined(ctx)
			var out []ingest.Source
			for _, s := range all {
				if s.Adapter == ingest.AdapterKafka && !s.Disabled && (hold == nil || !hold(s.ID)) {
					out = append(out, s)
				}
			}
			return out, err
		},
		Sink:    brokerSink{svc: svc},
		Secrets: kafkaOpener{k: kit},
		Dialer:  kit.dialer,
		Clock:   clock,
		Log:     on.log,
	}
	if on.observe != nil {
		cfg.Stat = on.observe.kafkaStat
	}
	m := kafkasource.New(cfg)
	on.kafka.m.Store(m)
	m.Start(ctx)
	return m.Close
}

// kafkaStat is kafkasource.Config.Stat: the signals of a minute of a consumer. It never fails the consumer; a signal that cannot be kept is said in the log.
func (o *observeDesk) kafkaStat(st kafkasource.Stat) {
	ctx, cancel := context.WithTimeout(o.base, 10*time.Second)
	defer cancel()
	f := observe.KafkaFacts{Source: st.Source, Minute: st.Minute, Problems: st.Problems, ConnectFailures: st.ConnectFailures, Lag: st.Lag, ReadDelay: st.ReadDelay}
	if err := o.svc.RecordKafka(ctx, kafkaKG, f); err != nil {
		o.log.Warn("the signals of a minute of a Kafka consumer could not be kept", "source", st.Source, "code", string(kernel.CodeOf(err)))
	}
}

// consumerChecks are the checks the health of a Kafka source is made of: what its consumer says now.
func consumerChecks(h *kafkaHolder, source string) []observe.Check {
	st, ok := h.status(source)
	if !ok {
		return nil
	}
	return observe.KafkaChecks(st.State, st.Reason, st.Lag())
}
