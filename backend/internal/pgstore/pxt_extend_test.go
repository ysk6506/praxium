package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The tests of the physical addition (ExtendStorageSchema, ADR-0145). Their names start with pxt so that they never meet a name of
// another test file of this folder.

// pxtTargets are the targets of the organisation properties of the model at the limits: nine object types and the trait every type
// has, a hundred properties each (the most one overlay may add), a thousand in all (the most all overlays may add).
var pxtTargets = []struct{ kind, id string }{
	{model.TargetObjectType, "ot.physical_server"}, {model.TargetObjectType, "ot.rack"}, {model.TargetObjectType, "ot.site"},
	{model.TargetObjectType, "ot.virtual_machine"}, {model.TargetObjectType, "ot.cpu"}, {model.TargetObjectType, "ot.drive"},
	{model.TargetObjectType, "ot.fan"}, {model.TargetObjectType, "ot.firewall"}, {model.TargetObjectType, "ot.database"},
	{model.TargetTrait, "tr.common"},
}

// pxtKinds and pxtGrades are what the properties of the model at the limits go through in turn, so every kind of value an
// organisation property may have is there, in every query schema of a grade.
var (
	pxtKinds  = []string{"vt.string", "vt.integer", "vt.number", "vt.boolean", "vt.time"}
	pxtGrades = []model.Sensitivity{model.SensitivityOpen, model.SensitivityRestricted, model.SensitivityConfidential}
)

// pxtOrgOf is the standard model with per properties on each of the first targets of pxtTargets, numbered from OrgNumberBase.
func pxtOrgOf(t *testing.T, targets, per int) SchemaModel {
	t.Helper()
	std, err := model.StandardDefinitions()
	noErr(t, "the standard definitions", err)
	var items []model.Overlay
	no := model.OrgNumberBase
	for i, target := range pxtTargets[:targets] {
		props := make([]model.Property, 0, per)
		for j := 0; j < per; j++ {
			name := fmt.Sprintf("pxt_%d_%d", i, j)
			p := sxProp(t, "pr.org."+strings.TrimPrefix(target.id, "ot.")+"."+name, "org."+name, no, pxtKinds[(i+j)%len(pxtKinds)], model.ChangeSlow)
			p.Sensitivity = pxtGrades[j%len(pxtGrades)]
			props = append(props, p)
			no++
		}
		items = append(items, model.NewOverlay(target.kind, target.id, props))
	}
	reg, errs := model.ComposeRegistry(std, items)
	if len(errs) > 0 {
		t.Fatalf("the model with %d organisation properties: %v", targets*per, errs)
	}
	search, err := pgschema.DefaultSearchSet(reg)
	noErr(t, "the search set", err)
	return SchemaModel{Registry: reg, Search: search, WithStats: true}
}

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
func pxtWatch(st *Store, p *pxtSteps) { st.schemaSeen = p.pxtSeen }

// pxtParts holds the query schemas of the plan of a model for a KG number, by the model, the token and the number (ADR-0258). The
// shape of a KG is read two or three times in a test and the plan is built each time from the same model for the same number: the
// generator allocates 250 MB for one plan of the standard model, which was most of the Go time of the tests of this file. The models
// of this file are the ones of pxtOrgOf, which name their search set by their registry; a model of another kind would need its search
// set in the key.
var pxtParts sync.Map // string -> []queryPart

// pxtPartsOf is queryParts(buildPlan(m, no)), made once for the same model, token and number.
func pxtPartsOf(t *testing.T, m SchemaModel, no int64) []queryPart {
	t.Helper()
	key := fmt.Sprintf("%s|%s|%d|%t", m.Registry.Hash(), m.token, no, m.WithStats)
	if got, ok := pxtParts.Load(key); ok {
		return got.([]queryPart)
	}
	plan, err := buildPlan(m, no)
	noErr(t, "the plan", err)
	parts, err := queryParts(plan)
	noErr(t, "the query schemas of the plan", err)
	pxtParts.Store(key, parts)
	return parts
}

// pxtShape is the physical shape of a KG as one text, with its number taken out so that the shapes of two KGs compare: the
// relations of its storage schema with their kind, the record (generator, hashes, manifest, state), and for each query schema
// whether its mark is the one of the plan of the model m for the KG (the marks hold the number of the KG, so they are compared
// with the plan and not with another KG).
func pxtShape(t *testing.T, admin *sql.DB, kg graph.KGID, m SchemaModel) string {
	t.Helper()
	no := int64(sxInt(t, admin, `SELECT kg_no FROM kg_schema_state WHERE kg_id = $1`, kg.String()))
	rels := sxText(t, admin, `SELECT COALESCE(string_agg(c.relname || ':' || c.relkind::text, ',' ORDER BY c.relname), '')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1`, pgschema.SchemaName(no))
	rec := sxText(t, admin, `SELECT generator_version || ' ' || registry_hash || ' ' || numbering_hash || ' ' || search_hash || ' ' || state || ' ' ||
		(manifest - 'kg_no')::text FROM kg_schema_state WHERE kg_id = $1`, kg.String())
	m.token = sxText(t, admin, `SELECT token FROM install_token`)
	parts := pxtPartsOf(t, m, no)
	var marks []string
	for _, part := range parts {
		have := sxText(t, admin, `SELECT COALESCE((SELECT obj_description(oid, 'pg_namespace') FROM pg_namespace WHERE nspname = $1), '-')`, part.name)
		marks = append(marks, fmt.Sprintf("%t", have == part.mark))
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
	kg := pgsrcKG(t, st, admin, 1, 0)
	org := pxtOrgOf(t, 2, 3)
	steps := &pxtSteps{}
	pxtWatch(st, steps)
	rec, err := st.ExtendStorageSchema(ctx, kg, org)
	noErr(t, "extend", err)
	names := pgschema.QuerySchemaNames(rec.KGNo)
	if steps.counts[schemaStepAdjust] != 1 || steps.counts[schemaStepQuery] != len(names) || steps.counts[schemaStepFresh] != 0 {
		t.Fatalf("the extension ran the transactions %v", steps.counts)
	}
	if rec.RegistryHash != org.Registry.Hash().String() || rec.State != string(pgschema.StateOK) || CheckSchemaMatch(rec, org) != nil {
		t.Fatalf("the record after the extension: %+v", rec)
	}
	server, _ := org.Registry.ObjectTypeByName("PhysicalServer")
	if docs := docAttrs(rec.Manifest)[server.TypeNo]; !docs[model.OrgNumberBase] || !docs[model.OrgNumberBase+2] || docs[model.OrgNumberBase+3] {
		t.Fatal("the document of the server has no place for the organisation properties")
	}
	open := pgschema.QuerySchemaName(rec.KGNo, model.SensitivityOpen, false)
	if n := sxInt(t, admin, `SELECT count(*) FROM information_schema.columns WHERE table_schema = $1 AND column_name = 'org.pxt_0_0'`, open); n == 0 {
		t.Fatal("no view of the open query schema has the column of an organisation property")
	}
	at := sxText(t, admin, `SELECT applied_at::text FROM kg_schema_state WHERE kg_id = $1`, kg.String())
	shape := pxtShape(t, admin, kg, org)
	*steps = pxtSteps{}
	again, err := st.ExtendStorageSchema(ctx, kg, org)
	noErr(t, "extend again", err)
	if steps.counts[schemaStepQuery] != 0 || steps.counts[schemaStepFresh] != len(names) {
		t.Fatalf("the extension to the same model ran the transactions %v", steps.counts)
	}
	if got := sxText(t, admin, `SELECT applied_at::text FROM kg_schema_state WHERE kg_id = $1`, kg.String()); got != at || pxtShape(t, admin, kg, org) != shape || again.RegistryHash != rec.RegistryHash {
		t.Fatal("the extension to the same model wrote the record or a query schema")
	}
}

// An extension that is stopped at any of its transactions (the first, or the one of any query schema) and is called again ends in
// the shape of one that ran through, the shape of a KG made from the model; and a second call after that changes nothing.
//
// [REQ-790]
func TestPxtAnExtensionStoppedAtAnyStepEndsInTheSameShapeWhenItIsCalledAgain(t *testing.T) {
	st, admin, dsn := pxtOpen(t)
	ctx := context.Background()
	org := pxtOrgOf(t, 2, 3)
	ref := pgsrcKG(t, st, admin, 1, 0)
	noErr(t, "the reference extension", func() error { _, err := st.ExtendStorageSchema(ctx, ref, org); return err }())
	want := pxtShape(t, admin, ref, org)
	steps := 1 + len(pgschema.QuerySchemaNames(1))
	// each stop is its own KG and its own Store (the one a stop watches is the Store's), so the stops run beside each other (ADR-0247)
	t.Run("stops", func(t *testing.T) {
		for stop := 1; stop <= steps; stop++ {
			t.Run(fmt.Sprintf("at %d", stop), func(t *testing.T) {
				t.Parallel()
				so, err := Open(ctx, Config{DSN: dsn})
				noErr(t, "the server of the stop", err)
				t.Cleanup(func() { _ = so.Close() })
				kg := pgsrcKG(t, so, admin, 1+stop, 0)
				pxtWatch(so, &pxtSteps{stopAt: stop})
				if _, err := so.ExtendStorageSchema(ctx, kg, org); !errors.Is(err, errPxtStop) {
					t.Fatalf("stopped at the transaction %d: %v", stop, err)
				}
				if stop == 1 && pxtShape(t, admin, kg, org) == want {
					t.Fatal("an extension stopped in its first transaction left the new shape")
				}
				so.schemaSeen = nil
				if _, err := so.ExtendStorageSchema(ctx, kg, org); err != nil {
					t.Fatalf("called again after a stop at the transaction %d: %v", stop, err)
				}
				if got := pxtShape(t, admin, kg, org); got != want {
					t.Fatalf("stopped at the transaction %d and called again, the shape differs in: %s", stop, pxtWhere(got, want))
				}
			})
		}
	})
}

// Two servers that extend the same KG at once take turns over the lock of its schema work: both succeed, every query schema is made
// once in all, and the shape is the one of a single extension.
//
// [REQ-790]
func TestPxtTwoServersThatExtendAtOnceTakeTurnsAndEachQuerySchemaIsMadeOnce(t *testing.T) {
	st, admin, dsn := pxtOpen(t)
	ctx := context.Background()
	kg := pgsrcKG(t, st, admin, 1, 0)
	other, err := Open(ctx, Config{DSN: dsn})
	noErr(t, "the second server", err)
	t.Cleanup(func() { _ = other.Close() })
	org := pxtOrgOf(t, 2, 3)
	both := &pxtSteps{}
	pxtWatch(st, both)
	pxtWatch(other, both)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, s := range []*Store{st, other} {
		wg.Add(1)
		go func(i int, s *Store) {
			defer wg.Done()
			_, errs[i] = s.ExtendStorageSchema(ctx, kg, org)
		}(i, s)
	}
	wg.Wait()
	noErr(t, "the first server", errs[0])
	noErr(t, "the second server", errs[1])
	names := len(pgschema.QuerySchemaNames(1))
	if both.counts[schemaStepAdjust] != 2 || both.counts[schemaStepQuery] != names || both.counts[schemaStepFresh] != names {
		t.Fatalf("the two extensions ran the transactions %v", both.counts)
	}
	ref := pgsrcKG(t, st, admin, 2, 0)
	st.schemaSeen = nil
	noErr(t, "a single extension", func() error { _, err := st.ExtendStorageSchema(ctx, ref, org); return err }())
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
func pxtOpen(t *testing.T) (*Store, *sql.DB, string) {
	t.Helper()
	sxParallel(t)
	dsn := NewTestDatabase(t)
	st, err := Open(context.Background(), Config{DSN: dsn})
	noErr(t, "open", err)
	t.Cleanup(func() { _ = st.Close() })
	admin, err := sql.Open("postgres", dsn)
	noErr(t, "admin", err)
	t.Cleanup(func() { _ = admin.Close() })
	return st, admin, dsn
}
