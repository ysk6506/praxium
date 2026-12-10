package pgstoreschema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"strings"
	"sync"
	"testing"
)

// pxtSteps counts the transactions of a making or an adjustment by their step, and can stop the work at the n-th of them (1 is
// the first), as a server that dies there does: that transaction is rolled back.
type pxtSteps struct {
	mu     sync.Mutex
	counts map[string]int
	seen   int
	stopAt int
}

var errPxtStop = errors.New("the server died")

func (p *pxtSteps) pxtSeen(_ context.Context, step string, _ *sql.Tx) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen++
	if p.stopAt > 0 && p.seen == p.stopAt {
		return errPxtStop
	}
	if p.counts == nil {
		p.counts = map[string]int{}
	}
	p.counts[step]++
	return nil
}

// pxtWatch makes the store tell p its steps from now on.
func pxtWatch(st *pgstore.Store, p *pxtSteps) { st.SchemaSeen = p.pxtSeen }

// pxtShape is the physical shape of a KG as one text, with its number taken out so that the shapes of two KGs compare: the
// relations of its storage schema with their kind, the record (generator, hashes, manifest, state), and for each query schema
// whether its mark is the one of the plan of the model m for the KG (the marks hold the number of the KG, so they are compared
// with the plan and not with another KG).
func pxtShape(t *testing.T, admin *sql.DB, kg graph.KGID, m pgstore.SchemaModel) string {
	t.Helper()
	no := int64(pgstorerig.SxInt(t, admin, `SELECT kg_no FROM kg_schema_state WHERE kg_id = $1`, kg.String()))
	rels := pgstorerig.SxText(t, admin, `SELECT COALESCE(string_agg(c.relname || ':' || c.relkind::text, ',' ORDER BY c.relname), '')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1`, pgschema.SchemaName(no))
	rec := pgstorerig.SxText(t, admin, `SELECT generator_version || ' ' || registry_hash || ' ' || numbering_hash || ' ' || search_hash || ' ' || state || ' ' ||
		(manifest - 'kg_no')::text FROM kg_schema_state WHERE kg_id = $1`, kg.String())
	m.Token = pgstorerig.SxText(t, admin, `SELECT token FROM install_token`)
	plan, err := pgstore.BuildPlan(m, no)
	pgstorerig.NoErr(t, "the plan", err)
	parts, err := pgstore.QueryParts(plan)
	pgstorerig.NoErr(t, "the query schemas of the plan", err)
	var marks []string
	for _, part := range parts {
		have := pgstorerig.SxText(t, admin, `SELECT COALESCE((SELECT obj_description(oid, 'pg_namespace') FROM pg_namespace WHERE nspname = $1), '-')`, part.Name)
		marks = append(marks, fmt.Sprintf("%t", have == part.Mark))
	}
	return rels + "|" + rec + "|" + strings.Join(marks, ",")
}

// A KG of the standard model is extended to the model with organisation properties: the record says the new model, the documents of
// the types have the new attributes, the views have their columns, every query schema is made again once. Extended again to the
// same model, nothing is written: the record keeps its time and every query schema is left as it is.
//
// [REQ-790]
func TestPxtAKGIsExtendedToAModelWithOrganisationPropertiesAndAgainIsNothing(t *testing.T) {
	st, admin, _ := pxtOpen(t)
	ctx := context.Background()
	kg := pgstorerig.PgsrcKG(t, st, admin, 1, 0)
	org := pgstorerig.PxtOrgOf(t, 2, 3)
	steps := &pxtSteps{}
	pxtWatch(st, steps)
	rec, err := st.ExtendStorageSchema(ctx, kg, org)
	pgstorerig.NoErr(t, "extend", err)
	names := pgschema.QuerySchemaNames(rec.KGNo)
	if steps.counts[pgstore.SchemaStepAdjust] != 1 || steps.counts[pgstore.SchemaStepQuery] != len(names) || steps.counts[pgstore.SchemaStepFresh] != 0 {
		t.Fatalf("the extension ran the transactions %v", steps.counts)
	}
	if rec.RegistryHash != org.Registry.Hash().String() || rec.State != string(pgschema.StateOK) || pgstore.CheckSchemaMatch(rec, org) != nil {
		t.Fatalf("the record after the extension: %+v", rec)
	}
	server, _ := org.Registry.ObjectTypeByName("PhysicalServer")
	if docs := pgstore.DocAttrs(rec.Manifest)[server.TypeNo]; !docs[model.OrgNumberBase] || !docs[model.OrgNumberBase+2] || docs[model.OrgNumberBase+3] {
		t.Fatal("the document of the server has no place for the organisation properties")
	}
	open := pgschema.QuerySchemaName(rec.KGNo, model.SensitivityOpen, false)
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM information_schema.columns WHERE table_schema = $1 AND column_name = 'org.pxt_0_0'`, open); n == 0 {
		t.Fatal("no view of the open query schema has the column of an organisation property")
	}
	at := pgstorerig.SxText(t, admin, `SELECT applied_at::text FROM kg_schema_state WHERE kg_id = $1`, kg.String())
	shape := pxtShape(t, admin, kg, org)
	*steps = pxtSteps{}
	again, err := st.ExtendStorageSchema(ctx, kg, org)
	pgstorerig.NoErr(t, "extend again", err)
	if steps.counts[pgstore.SchemaStepQuery] != 0 || steps.counts[pgstore.SchemaStepFresh] != len(names) {
		t.Fatalf("the extension to the same model ran the transactions %v", steps.counts)
	}
	if got := pgstorerig.SxText(t, admin, `SELECT applied_at::text FROM kg_schema_state WHERE kg_id = $1`, kg.String()); got != at || pxtShape(t, admin, kg, org) != shape || again.RegistryHash != rec.RegistryHash {
		t.Fatal("the extension to the same model wrote the record or a query schema")
	}
}

// An extension that is stopped at any of its transactions (the first, or the one of any query schema) and is called again ends in
// the shape of one that ran through, the shape of a KG made from the model; and a second call after that changes nothing.
//
// [REQ-790]
func TestPxtAnExtensionStoppedAtAnyStepEndsInTheSameShapeWhenItIsCalledAgain(t *testing.T) {
	st, admin, _ := pxtOpen(t)
	ctx := context.Background()
	org := pgstorerig.PxtOrgOf(t, 2, 3)
	ref := pgstorerig.PgsrcKG(t, st, admin, 1, 0)
	pgstorerig.NoErr(t, "the reference extension", func() error { _, err := st.ExtendStorageSchema(ctx, ref, org); return err }())
	want := pxtShape(t, admin, ref, org)
	steps := 1 + len(pgschema.QuerySchemaNames(1))
	for stop := 1; stop <= steps; stop++ {
		kg := pgstorerig.PgsrcKG(t, st, admin, 1+stop, 0)
		pxtWatch(st, &pxtSteps{stopAt: stop})
		if _, err := st.ExtendStorageSchema(ctx, kg, org); !errors.Is(err, errPxtStop) {
			t.Fatalf("stopped at the transaction %d: %v", stop, err)
		}
		if stop == 1 && pxtShape(t, admin, kg, org) == want {
			t.Fatal("an extension stopped in its first transaction left the new shape")
		}
		st.SchemaSeen = nil
		if _, err := st.ExtendStorageSchema(ctx, kg, org); err != nil {
			t.Fatalf("called again after a stop at the transaction %d: %v", stop, err)
		}
		if got := pxtShape(t, admin, kg, org); got != want {
			t.Fatalf("stopped at the transaction %d and called again, the shape differs in: %s", stop, pxtWhere(got, want))
		}
	}
}

// Two servers that extend the same KG at once take turns over the lock of its schema work: both succeed, every query schema is made
// once in all, and the shape is the one of a single extension.
//
// [REQ-790]
func TestPxtTwoServersThatExtendAtOnceTakeTurnsAndEachQuerySchemaIsMadeOnce(t *testing.T) {
	st, admin, dsn := pxtOpen(t)
	ctx := context.Background()
	kg := pgstorerig.PgsrcKG(t, st, admin, 1, 0)
	other, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn})
	pgstorerig.NoErr(t, "the second server", err)
	t.Cleanup(func() { _ = other.Close() })
	org := pgstorerig.PxtOrgOf(t, 2, 3)
	both := &pxtSteps{}
	pxtWatch(st, both)
	pxtWatch(other, both)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, s := range []*pgstore.Store{st, other} {
		wg.Add(1)
		go func(i int, s *pgstore.Store) {
			defer wg.Done()
			_, errs[i] = s.ExtendStorageSchema(ctx, kg, org)
		}(i, s)
	}
	wg.Wait()
	pgstorerig.NoErr(t, "the first server", errs[0])
	pgstorerig.NoErr(t, "the second server", errs[1])
	names := len(pgschema.QuerySchemaNames(1))
	if both.counts[pgstore.SchemaStepAdjust] != 2 || both.counts[pgstore.SchemaStepQuery] != names || both.counts[pgstore.SchemaStepFresh] != names {
		t.Fatalf("the two extensions ran the transactions %v", both.counts)
	}
	ref := pgstorerig.PgsrcKG(t, st, admin, 2, 0)
	st.SchemaSeen = nil
	pgstorerig.NoErr(t, "a single extension", func() error { _, err := st.ExtendStorageSchema(ctx, ref, org); return err }())
	if pxtShape(t, admin, kg, org) != pxtShape(t, admin, ref, org) {
		t.Fatal("two extensions at once left another shape than one")
	}
}

// pxtWhere names the parts of two shapes that differ (the relations, the record, the marks of the query schemas).
func pxtWhere(got, want string) string {
	g, w := strings.Split(got, "|"), strings.Split(want, "|")
	var out []string
	for i, name := range []string{"the relations", "the record", "the marks " + g[len(g)-1] + " (want " + w[len(w)-1] + ")"} {
		if i < len(g) && i < len(w) && g[i] != w[i] {
			out = append(out, name)
		}
	}
	return strings.Join(out, ", ")
}

// pxtOpen is a store of a server (the standard model with its statistics objects and its query schema) on a new empty database,
// with a handle on the database and its DSN, for a second store on it. The test runs beside the others of this unit.
func pxtOpen(t *testing.T) (*pgstore.Store, *sql.DB, string) {
	t.Helper()
	pgstorerig.SxParallel(t)
	dsn := pgstore.NewTestDatabase(t)
	st, err := pgstore.Open(context.Background(), pgstore.Config{DSN: dsn})
	pgstorerig.NoErr(t, "open", err)
	t.Cleanup(func() { _ = st.Close() })
	admin, err := sql.Open("postgres", dsn)
	pgstorerig.NoErr(t, "admin", err)
	t.Cleanup(func() { _ = admin.Close() })
	return st, admin, dsn
}
