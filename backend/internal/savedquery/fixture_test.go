package savedquery

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// The world of the tests: a database with one KG of a small model (a machine with a serial that is open, a number of cpus that is restricted and
// a boot password that is confidential), the executor on it and the service of the saved queries on both.

func fxID[K any](t *testing.T, raw string) kernel.ID[K] {
	t.Helper()
	id, err := kernel.ParseID[K](raw)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func fxProp(t *testing.T, id, name string, no int, vt string, s model.Sensitivity) model.Property {
	t.Helper()
	return model.Property{ID: fxID[model.PropertyKind](t, id), AttrNo: no, Name: name, ValueType: fxID[model.ValueTypeKind](t, vt), ChangeClass: model.ChangeSlow, Sensitivity: s}
}

func fxModel(t *testing.T) pgstore.SchemaModel { return fxModelScoped(t, false) }

// fxModelScoped is the model with a scope key on the machine (the team) when scoped is set.
func fxModelScoped(t *testing.T, scoped bool) pgstore.SchemaModel {
	t.Helper()
	common := model.Trait{ID: fxID[model.TraitKind](t, "tr.common"), Name: "Common",
		Properties: []model.Property{fxProp(t, "pr.common.name", "name", 1, "vt.string", ""), fxProp(t, "pr.common.life", "life", 4, "vt.string", "")}}
	machine := model.ObjectType{ID: fxID[model.ObjectTypeKind](t, "ot.machine"), TypeNo: 1, Name: "Machine", Namespace: model.NamespaceStd, Layer: model.LayerHardware,
		Status: model.StatusActive, Traits: []model.TraitID{fxID[model.TraitKind](t, "tr.common")}, Properties: []model.Property{
			fxProp(t, "pr.machine.serial", "serial", 10, "vt.string", ""),
			fxProp(t, "pr.machine.cpus", "cpus", 11, "vt.integer", model.SensitivityRestricted),
			fxProp(t, "pr.machine.boot", "boot", 12, "vt.string", model.SensitivityConfidential)}}
	if scoped {
		team := fxProp(t, "pr.machine.team", "org.team", model.OrgNumberBase, "vt.string", "")
		team.Namespace, team.ScopeKey = model.NamespaceOrg, true
		machine.Properties = append(machine.Properties, team)
	}
	reg, err := model.NewRegistry(model.Definitions{ModelVersion: 1, Traits: []model.Trait{common}, ObjectTypes: []model.ObjectType{machine}})
	if err != nil {
		t.Fatal(err)
	}
	return pgstore.SchemaModel{Registry: reg, Search: pgschema.NewSearchSet(), WithStats: true}
}

type world struct {
	t     *testing.T
	pool  *pgconn.Pool
	exec  *queryexec.Executor
	audit *queryexec.MemoryAudit
	svc   *Service
	rec   pgstore.SchemaRecord
	// scoped says that the machines have a team, a scope key.
	scoped bool
}

func (w *world) run(q string, args ...any) {
	w.t.Helper()
	tx, err := w.pool.DB().BeginTx(context.Background(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(context.Background(), q, args...); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

func newWorld(t *testing.T) *world { return newWorldScoped(t, false) }

// newWorldScoped is the world of the tests; with scoped set the machines have a team (SN-A and SN-B of team a, SN-C of team b) that is a scope key.
func newWorldScoped(t *testing.T, scoped bool) *world {
	t.Helper()
	ctx := context.Background()
	dsn := pgconn.NewTestDatabase(t)
	st, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pool, err := pgconn.Open(ctx, pgconn.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	w := &world{t: t, pool: pool, audit: queryexec.NewMemoryAudit(0), scoped: scoped}
	kg := fxID[graph.KGKind](t, "kg-0000000000000001")
	if w.rec, err = st.CreateStorageSchema(ctx, kg, fxModelScoped(t, scoped)); err != nil {
		t.Fatal(err)
	}
	w.run(fmt.Sprintf(`INSERT INTO %s (id, state, hash_sum, input_digest, applied_seq, readable_through, history_floor) VALUES (1, 'serving', '\x00', '\x00', 5, 5, 0)`,
		pgschema.Qualified(w.rec.Schema(), pgschema.TableHead)))
	w.run(`INSERT INTO kg_catalog (kg_id, kg_no, name, role, base_kg_id, definition_set_hash, created_at) VALUES ('kg-0000000000000001', $1, 'main', 'production', '', '\x00', now())`, w.rec.KGNo)
	for n, serial := range []string{"SN-A", "SN-B", "SN-C"} {
		w.row(int64(n+1), serial, 4+n)
	}
	if err := queryexec.Harden(ctx, pool.DB()); err != nil {
		t.Fatal(err)
	}
	if w.exec, err = queryexec.New(ctx, queryexec.Config{Pool: pool, Audit: w.audit}); err != nil {
		t.Fatal(err)
	}
	if w.svc, err = New(Config{Pool: pool, Runner: w.exec, Clock: kernel.SystemClock{}, Log: slogDiscard()}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) row(no int64, serial string, cpus int) {
	w.t.Helper()
	team := ""
	if w.scoped {
		team = fmt.Sprintf(`, "%d": {"v": %q, "g": 0, "b": "configured", "t": "2026-01-01T00:00:00Z", "r": "r"}`, model.OrgNumberBase, map[string]string{"SN-A": "a", "SN-B": "a", "SN-C": "b"}[serial])
	}
	doc := fmt.Sprintf(`{"10": {"v": %q, "g": 0, "b": "configured", "t": "2026-01-01T00:00:00Z", "r": "r"}, "11": {"v": %d, "g": 0, "b": "configured", "t": "2026-01-01T00:00:00Z", "r": "r"},
		"12": {"v": "secret", "g": 0, "b": "configured", "t": "2026-01-01T00:00:00Z", "r": "r"}%s}`, serial, cpus, team)
	w.run(fmt.Sprintf(`INSERT INTO %s (obj_no, ref, type_no, name, min_grade, seq_from) VALUES ($1::bigint, 'ref-'||$1::bigint::text, 1, 'obj'||$1::bigint::text, 0, 1)`,
		pgschema.Qualified(w.rec.Schema(), pgschema.TableObject)), no)
	w.run(fmt.Sprintf(`INSERT INTO %s (obj_no, ref, name, min_grade, doc, content_hash, row_hash, seq_from)
		VALUES ($1::bigint, 'ref-'||$1::bigint::text, 'obj'||$1::bigint::text, 0, $2::jsonb, '\x00', '\x00', 1)`, pgschema.Qualified(w.rec.Schema(), pgschema.TypeTable(1))), no, doc)
}

// doc is a plain query that the tests change.
func doc(id, sql string, params ...Param) Doc {
	return Doc{ID: id, Title: "Title of " + id, Description: "What " + id + " is for.", SQL: sql, Params: params}
}

func (w *world) create(d Doc) (Record, error) {
	return w.svc.Create(context.Background(), SaveInput{Doc: d, Actor: "editor-1"})
}

func (w *world) must(d Doc) Record {
	w.t.Helper()
	rec, err := w.create(d)
	if err != nil {
		w.t.Fatalf("%s: %v", d.ID, err)
	}
	return rec
}

func problemCodes(err error) string {
	ie, ok := err.(*InvalidError)
	if !ok {
		return fmt.Sprint(err)
	}
	var codes []string
	for _, p := range ie.Problems {
		codes = append(codes, p.Code+"@"+p.Pointer)
	}
	return strings.Join(codes, " ")
}

func (w *world) call(id string, grade model.Sensitivity, params map[string]any) (*queryexec.Result, error) {
	res, _, err := w.svc.Run(context.Background(), Call{ID: id, Params: params, Grade: grade, Caller: queryexec.Caller{Account: "svc-1"}})
	return res, err
}
