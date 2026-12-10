package pgstore

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// [REQ-1284] [ADR-0219] the ones that hold rows about a KG (the observability and the alerts) are told when a delete of the KG is done, once, with the KG, and not
// when it stops before its end.
func TestKgdTheHooksAreToldWhenADeleteIsDone(t *testing.T) {
	pgconn.TestInParallel(t)
	ctx := context.Background()
	st, admin, _ := kgdOpen(t)
	var mu sync.Mutex
	var told []graph.KGID
	st.AfterDelete(func(kg graph.KGID) {
		mu.Lock()
		defer mu.Unlock()
		told = append(told, kg)
	})
	kg := pgsrcKG(t, st, admin, 1, 1)
	st.StopDeleteAt(deleteStepLast, errKgdStop)
	if err := st.DeleteKG(ctx, kg); !errors.Is(err, errKgdStop) {
		t.Fatalf("the delete that stops: %v", err)
	}
	mu.Lock()
	if len(told) != 0 {
		t.Errorf("told of a delete that did not end: %v", told)
	}
	mu.Unlock()
	if err := st.DeleteKG(ctx, kg); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(told) != 1 || told[0] != kg {
		t.Errorf("told %v, want the KG once", told)
	}
}
