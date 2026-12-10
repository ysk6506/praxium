package pgstore

import (
	"context"
	"database/sql"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"strconv"
	"testing"
	"time"
)

// ssuOldKG makes a KG with the standard model and turns it into one that the generator before made.
func ssuOldKG(t *testing.T, st *Store, admin *sql.DB, n int) (graph.KGID, string) {
	t.Helper()
	m := sxStandard(t, true)
	kg := sxKG(t, n)
	if _, err := st.CreateKG(context.Background(), graph.KG{ID: kg, Name: "old" + strconv.Itoa(n), Role: graph.RoleTest, DefinitionSetHash: m.Registry.Hash(),
		CreatedAt: time.Unix(1000, 0)}); err != nil {
		t.Fatal(err)
	}
	rec, err := st.StorageSchema(context.Background(), kg)
	if err != nil {
		t.Fatal(err)
	}
	igtStripIngest(t, admin, rec.Schema(), kg)
	return kg, rec.Schema()
}

func ssuGenerator(t *testing.T, st *Store, kg graph.KGID) int {
	t.Helper()
	rec, err := st.StorageSchema(context.Background(), kg)
	if err != nil {
		t.Fatal(err)
	}
	return rec.GeneratorVersion
}
