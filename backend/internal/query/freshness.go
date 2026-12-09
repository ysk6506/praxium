package query

import (
	"context"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Observer tells when a source last read everything it gives (ADR-0199 decision 3). A value that did not change is not written again, so
// the time stored with it is when it last changed, not when it was last seen; a source that was read in full since then has seen it
// again. ObservedThrough gives, by source id, the start of the last full run of the source that succeeded. A source it does not name has no
// such run. It is the part of the ingestion that the reads know of, and nothing else.
type Observer interface {
	ObservedThrough(ctx context.Context, kg graph.KGID) (map[string]time.Time, error)
}

// WithObserver is the engine with an observer: the values it reads are as fresh as the last full read of their source.
func (e *Engine) WithObserver(o Observer) *Engine {
	other := *e
	other.obs = o
	return &other
}

// ValueFreshness is how fresh one value is: the time it was last observed, its age, and the period its property expects.
type ValueFreshness struct {
	// State is fresh, stale, no_expected_period or unknown (a period is expected and the time is not known).
	State      string `json:"state"`
	ObservedAt string `json:"observed_at,omitempty"`
	// AgeSeconds is left out when the time is not known.
	AgeSeconds *int64 `json:"age_seconds,omitempty"`
	// ExpectedSeconds is left out for a property with no expected period.
	ExpectedSeconds *int64 `json:"expected_seconds,omitempty"`
}

// observedAt is when a value was last observed: the time its source wrote it, or the start of the last full read of the source when that is
// later. ref names the record the value came from, its first part being the source. The time is zero when none is known.
func (r *read) observedAt(seen, ref string) time.Time { return ObservedAt(r.observed, seen, ref) }

// ObservedAt is when a value written at seen from the record ref was last observed, given the last full read of each source (nil: none known): the later of
// the two. The reader over the query schema tells freshness by the same rule as the engine of the snapshots (ADR-0198).
func ObservedAt(observed map[string]time.Time, seen, ref string) time.Time {
	t, err := time.Parse(time.RFC3339, seen)
	if err != nil {
		t = time.Time{}
	}
	if src, _, ok := strings.Cut(ref, "/"); ok && observed != nil {
		if o, has := observed[src]; has && o.After(t) {
			t = o
		}
	}
	return t
}

// FreshOf is the freshness of a value of the property last observed at obs.
func FreshOf(p model.Property, obs, now time.Time) ValueFreshness { return freshOf(p, obs, now) }

// freshOf is the freshness of a value last observed at obs, by the period its property expects.
func freshOf(p model.Property, obs, now time.Time) ValueFreshness {
	period, expects := p.EffectiveFreshness()
	f := ValueFreshness{State: FreshnessNoPeriod}
	if !obs.IsZero() {
		age := max(int64(now.Sub(obs)/time.Second), 0)
		f.ObservedAt, f.AgeSeconds = obs.UTC().Format(time.RFC3339), &age
	}
	if !expects {
		return f
	}
	sec := int64(period / time.Second)
	f.ExpectedSeconds = &sec
	switch {
	case obs.IsZero():
		f.State = FreshnessUnknown
	case now.Sub(obs) > period:
		f.State = FreshnessStale
	default:
		f.State = FreshnessFresh
	}
	return f
}
