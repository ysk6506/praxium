package pgstoreapply

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"testing"
)

// [REQ-684]
func TestPgsrcDeletingAKGOrDroppingItsSchemaTakesTheSourcesOffFirstEvenWithARunThatIsNotOver(t *testing.T) {
	ctx := context.Background()
	st, admin := pgstorerig.SxOpen(t)
	first := pgstorerig.PgsrcKG(t, st, admin, 1, 3)
	second := pgstorerig.PgsrcKG(t, st, admin, 2, 2)
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM source_state`); n != 5 {
		t.Fatalf("%d sources", n)
	}
	if err := st.DeleteKG(ctx, first); err != nil {
		t.Fatal(err)
	}
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM source_state WHERE kg_id = $1`, first.String()); n != 0 {
		t.Errorf("%d sources of the deleted KG stayed", n)
	}
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM sync_run WHERE kg_id = $1`, first.String()); n != 0 {
		t.Errorf("%d runs of the deleted KG stayed", n)
	}
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM source_state WHERE kg_id = $1`, second.String()); n != 2 {
		t.Errorf("the other KG has %d sources", n)
	}
	if err := st.DropStorageSchema(ctx, second); err != nil {
		t.Fatal(err)
	}
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM source_state`); n != 0 {
		t.Errorf("%d sources stayed after the schema was dropped", n)
	}
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_namespace WHERE nspname IN ($1, $2)`, pgschema.SchemaName(1), pgschema.SchemaName(2)); n != 0 {
		t.Errorf("%d schemas stayed", n)
	}
}
