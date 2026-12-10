package kafkasource

import (
	"context"
	"errors"
	"io"
	"sort"
	"time"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// What the consumer keeps of what it did (the state, the counts, the positions, the minute windows for the signals) and what it makes of what the client tells it.

// maxRecentProblems is how many of the latest problem messages the status keeps.
const maxRecentProblems = 20

func (c *consumer) setState(state, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != state || c.reason != reason {
		c.state, c.reason, c.since = state, reason, c.now()
	}
}

// stop is called when the source is gone; run ends with its context.
func (c *consumer) stop() { c.setState(ingest.KafkaStopped, "") }

func (c *consumer) status() ingest.KafkaStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := ingest.KafkaStatus{State: c.state, Reason: c.reason, Group: c.src.Kafka.Group, Since: c.since, Received: c.received, Problems: c.problems,
		ConnectFailures: c.connFail, CommitFailures: c.comFail, LastMessageAt: c.last, ReadDelay: c.delay, RecentProblems: append([]ingest.KafkaProblem(nil), c.recent...)}
	keys := make([]tp, 0, len(c.assigned))
	for k := range c.assigned {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].topic != keys[j].topic {
			return keys[i].topic < keys[j].topic
		}
		return keys[i].part < keys[j].part
	})
	for _, k := range keys {
		p := ingest.KafkaPartition{Dataset: c.byTopic[k.topic].ID, Topic: k.topic, Partition: k.part, Position: -1, End: -1, Lag: -1}
		if v, ok := c.pos[k]; ok {
			p.Position = v
		}
		if v, ok := c.end[k]; ok {
			p.End = v
		}
		if p.Position >= 0 && p.End >= 0 {
			p.Lag = max(0, p.End-p.Position)
		}
		st.Partitions = append(st.Partitions, p)
	}
	return st
}

func (c *consumer) noteProblem(r *kgo.Record, ds, reason string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.problems++
	c.window(now).Problems[ds]++
	c.recent = append(c.recent, ingest.KafkaProblem{Dataset: ds, Topic: r.Topic, Partition: r.Partition, Offset: r.Offset, Reason: reason, At: now})
	if len(c.recent) > maxRecentProblems {
		c.recent = c.recent[len(c.recent)-maxRecentProblems:]
	}
}

// window is the counts of the minute of now; the caller holds the lock.
func (c *consumer) window(now time.Time) *Stat {
	m := now.UTC().Truncate(time.Minute)
	w := c.wins[m]
	if w == nil {
		w = &Stat{Source: c.src.ID, Minute: m, Problems: map[string]int{}, Lag: map[string]int64{}}
		c.wins[m] = w
	}
	return w
}

// takeStats gives the counts of the minutes that are over (all of them when all is set) and forgets them.
func (c *consumer) takeStats(now time.Time, all bool) []Stat {
	c.mu.Lock()
	defer c.mu.Unlock()
	cur := now.UTC().Truncate(time.Minute)
	var out []Stat
	for m, w := range c.wins {
		if all || m.Before(cur) {
			out = append(out, *w)
			delete(c.wins, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Minute.Before(out[j].Minute) })
	return out
}

func (c *consumer) onAssigned(_ context.Context, _ *kgo.Client, got map[string][]int32) {
	c.mu.Lock()
	for t, ps := range got {
		for _, p := range ps {
			c.assigned[tp{t, p}] = true
		}
	}
	c.mu.Unlock()
}

func (c *consumer) onRevoked(_ context.Context, _ *kgo.Client, lost map[string][]int32) {
	c.mu.Lock()
	for t, ps := range lost {
		for _, p := range ps {
			delete(c.assigned, tp{t, p})
			delete(c.pos, tp{t, p})
			delete(c.end, tp{t, p})
		}
	}
	c.mu.Unlock()
}

// hooks tell the consumer how its connections end, as codes.
type hooks struct{ c *consumer }

func (h hooks) OnBrokerConnect(_ kgo.BrokerMetadata, _ time.Duration, conn egress.Conn, err error) {
	c := h.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.streak, c.streakReason = 0, ""
		return
	}
	c.connFail++
	c.streak++
	c.streakReason = classify(err)
	now := c.now()
	c.window(now).ConnectFailures++
}

// noteFetchError is what the client says when a fetch fails for a reason of the topic or the group.
func (c *consumer) noteFetchError(err error) {
	reason := classify(err)
	if reason == ingest.KafkaReasonUnknown {
		return
	}
	c.mu.Lock()
	c.streak++
	c.streakReason = reason
	c.mu.Unlock()
}

// classify gives the reason code of an error of the client. It reads the kind of the error and never its words, which may name a broker.
func classify(err error) string {
	var ee *egress.Error
	if errors.As(err, &ee) {
		switch {
		case ee.Kind == egress.KindPolicy && ee.Reason == egress.ReasonBrokerNotListed:
			return ingest.KafkaReasonNotListed
		case ee.Kind == egress.KindPolicy:
			return ingest.KafkaReasonEgress
		case ee.Kind == egress.KindTLS:
			return ingest.KafkaReasonTLS
		}
		return ingest.KafkaReasonUnreachable
	}
	switch {
	case errors.Is(err, kerr.SaslAuthenticationFailed), errors.Is(err, kerr.UnsupportedSaslMechanism), errors.Is(err, kerr.IllegalSaslState):
		return ingest.KafkaReasonAuth
	case errors.Is(err, kerr.TopicAuthorizationFailed), errors.Is(err, kerr.GroupAuthorizationFailed), errors.Is(err, kerr.ClusterAuthorizationFailed):
		return ingest.KafkaReasonDenied
	case errors.Is(err, kerr.UnknownTopicOrPartition):
		return ingest.KafkaReasonTopicMissing
	}
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ingest.KafkaReasonUnreachable
	}
	return ingest.KafkaReasonUnknown
}
