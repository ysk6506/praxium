package pgstore_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// [REQ-1842] The store says it is ready while the database answers and says why when it does not (ADR-0252): a closed pool is told as an error.
func TestRdyTheStoreIsReadyWhileTheDatabaseAnswers(t *testing.T) {
	st := pgstore.NewTestStore(t)
	if st == nil {
		return
	}
	ctx := context.Background()
	if err := st.Ready(ctx); err != nil {
		t.Fatalf("a database that answers: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.Ready(ctx); err == nil {
		t.Fatal("a store whose pool is closed does not answer")
	}
}
