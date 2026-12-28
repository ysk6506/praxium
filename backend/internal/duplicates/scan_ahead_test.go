package duplicates_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// bulkIndex is an index that also answers many lookups at once, and counts the lookups made one at a time.
type bulkIndex struct {
	duplicates.Index
	single int
}

func (b *bulkIndex) Find(ctx context.Context, typeID model.ObjectTypeID, fact, value string, limit int) ([]graph.ObjectID, error) {
	b.single++
	return b.Index.Find(ctx, typeID, fact, value, limit)
}

func (b *bulkIndex) FindEach(ctx context.Context, asks []duplicates.Ask, limit int) ([][]graph.ObjectID, error) {
	out := make([][]graph.ObjectID, len(asks))
	for i, a := range asks {
		var err error
		if out[i], err = b.Index.Find(ctx, a.Type, a.Fact, a.Value, limit); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// openStore is a store that says which objects are in an open candidate, and keeps the objects whose candidates were made stale.
type openStore struct {
	duplicates.Store
	staled []graph.ObjectID
}

func (s *openStore) OpenOf(ctx context.Context, kg graph.KGID, _ []graph.ObjectID) (map[graph.ObjectID]bool, error) {
	list, err := s.List(ctx, kg, duplicates.Filter{State: duplicates.StateOpen}, "", 100)
	out := map[graph.ObjectID]bool{}
	for _, c := range list {
		out[c.A], out[c.B] = true, true
	}
	return out, err
}

func (s *openStore) StaleExcept(ctx context.Context, kg graph.KGID, obj graph.ObjectID, keep []string, at time.Time) error {
	s.staled = append(s.staled, obj)
	return s.Store.StaleExcept(ctx, kg, obj, keep, at)
}

// [REQ-1709]
// The scan that reads ahead finds and makes stale what the scan that reads one at a time does; it asks the index for many values at once and makes candidates stale
// only for the objects that are in an open one.
func TestTheScanThatReadsAheadFindsWhatTheScanThatReadsOneAtATimeFinds(t *testing.T) {
	w := newWorld(t)
	w.apply(w.bySerial("SN-1", "192.0.2.10"), w.byName("srv-1.example.test", "192.0.2.10"), w.bySerial("SN-2", "192.0.2.20"), w.bySerial("SN-3", "192.0.2.30"))
	one, many := duplicates.NewMemStore(), &openStore{Store: duplicates.NewMemStore()}
	clock := kernel.NewManualClock(epoch())
	pass := func() (duplicates.PassResult, duplicates.PassResult) {
		t.Helper()
		s := w.scanner(one, duplicates.Options{})
		s.Clock = clock
		a, err := s.Pass(w.ctx, w.kg.ID)
		if err != nil {
			t.Fatal(err)
		}
		s = w.scanner(many, duplicates.Options{})
		ix := &bulkIndex{Index: s.Index}
		s.Index, s.Clock = ix, clock
		b, err := s.Pass(w.ctx, w.kg.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ix.single != 0 {
			t.Fatalf("%d lookups made one at a time", ix.single)
		}
		return a, b
	}
	same := func(want, got duplicates.PassResult, state string) {
		t.Helper()
		if want != got {
			t.Fatalf("one at a time %+v, read ahead %+v", want, got)
		}
		a, _ := one.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 50)
		b, _ := many.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 50)
		if len(a) != 1 || a[0].State != state || !reflect.DeepEqual(a, b) {
			t.Fatalf("candidates:\n%+v\n%+v", a, b)
		}
	}
	want, got := pass()
	same(want, got, duplicates.StateOpen)
	if len(many.staled) != 2 {
		t.Fatalf("made stale for %d objects, want the two of the candidate", len(many.staled))
	}
	// the address of one of the two goes: the candidate is stale in both
	w.apply(w.bySerial("SN-1", "192.0.2.99"))
	want, got = pass()
	same(want, got, duplicates.StateStale)
}
