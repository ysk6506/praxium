package kgsql

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// lastRead is an observer that says when each source was last read in full.
type lastRead map[string]time.Time

func (l lastRead) ObservedThrough(context.Context, graph.KGID) (map[string]time.Time, error) {
	return l, nil
}

// [REQ-108] [REQ-589] [REQ-140]
// The values of an object are as fresh through the executor as through the engine of the snapshots (ADR-0199): each value says how long ago it was observed
// against the period its property expects, a value of a source that was read in full since it was written is as fresh as that read, max_staleness cuts by
// the same time, and the answer says how many values were stale. A read of a past point has no such lift.
func TestTheValuesOfAnObjectAreAsFreshThroughTheExecutorAsThroughTheSnapshots(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRig(t, 9, 500)
	ctx := context.Background()
	items, err := r.old.Find(ctx, query.FindInput{Common: query.Common{KG: graph.MainAlias, Shape: query.ShapeItems, Limit: 40}}, query.AllowAll())
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]bool{}
	for _, it := range items.Data.Items {
		a, err := r.old.Get(ctx, query.GetInput{Common: query.Common{KG: graph.MainAlias}, ObjectID: it.ObjectID}, query.AllowAll())
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range a.Data.Attributes {
			if src, _, ok := strings.Cut(v.SourceRef, "/"); ok {
				sources[src] = true
			}
		}
	}
	if len(sources) == 0 {
		t.Fatal("the world has no source to lift")
	}
	var all, half lastRead = lastRead{}, lastRead{}
	n := 0
	for src := range sources {
		all[src] = rigStart
		if n++; n%2 == 0 {
			half[src] = rigStart
		}
	}
	seq := r.head - 1
	cases := []struct {
		name  string
		obs   query.Observer
		stale time.Duration
		seq   *int64
	}{
		{"no observer", nil, 0, nil},
		{"every source read now", all, 0, nil},
		{"half of the sources read now", half, 0, nil},
		{"a staleness of a week", half, 7 * 24 * time.Hour, nil},
		{"a staleness of a minute", all, time.Minute, nil},
		{"a past point is not lifted", all, 0, &seq},
	}
	compared, withFreshness := 0, 0
	for _, c := range cases {
		old, rd := r.old, r.rd
		if c.obs != nil {
			old, rd = old.WithObserver(c.obs), rd.WithObserver(c.obs)
		}
		for _, it := range items.Data.Items {
			in := query.GetInput{Common: query.Common{KG: graph.MainAlias, MaxStaleness: c.stale, ChangeSeq: c.seq}, ObjectID: it.ObjectID,
				Include: []string{query.IncludeAttributes, query.IncludeEvidence}}
			var fa, fb query.Freshness
			ok := r.same("get with "+c.name+" "+it.ObjectID,
				func() (string, error) {
					a, err := old.Get(ctx, in, query.AllowAll())
					fa = a.Meta.Freshness
					return gotten(t, a.Data) + show(t, a.Meta.Freshness), err
				},
				func() (string, error) {
					a, err := rd.Get(ctx, everything, in)
					fb = a.Meta.Freshness
					return gotten(t, a.Data) + show(t, a.Meta.Freshness), err
				})
			if !ok {
				return
			}
			compared++
			if fa.State != query.FreshnessNoPeriod || fb.StaleCount > 0 {
				withFreshness++
			}
		}
	}
	if compared < 100 || withFreshness == 0 {
		t.Fatalf("%d answers compared, %d with a freshness to tell", compared, withFreshness)
	}
	var _ kernel.Clock = r.clock
}
