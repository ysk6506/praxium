package pgstorerig

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"time"
)

// pgsrcKG makes a KG of the standard model with the number its id says and puts sources to it with SQL.
func PgsrcKG(t TB, st *pgstore.Store, admin *sql.DB, n, sources int) graph.KGID {
	t.Helper()
	ctx := context.Background()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	id, err := kernel.ParseID[graph.KGKind](fmt.Sprintf("kg-%016x", n))
	if err != nil {
		t.Fatal(err)
	}
	kg, err := st.CreateKG(ctx, graph.KG{ID: id, Name: fmt.Sprintf("pgsrc%d", n), Role: graph.RoleTest, DefinitionSetHash: reg.Hash(), CreatedAt: time.Unix(1000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= sources; i++ {
		src := IgrSource(t, admin, kg.ID.String(), fmt.Sprintf("src_%d", i))
		steps, err := pgschema.SourcePartitionSteps(int64(n), int64(src))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range steps {
			if _, err := admin.ExecContext(ctx, s.SQL); err != nil {
				t.Fatalf("%s: %v", s.Name, err)
			}
		}
		if err := IgrRun(admin, kg.ID.String(), src, pgschema.RunReceiving); err != nil {
			t.Fatal(err)
		}
	}
	return kg.ID
}
