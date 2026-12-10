package queryexec

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The world of the tests: a database with two KGs of the same small model, the executor on it, and the helpers to put rows in the storage schema
// of a KG as the loader would. Names start with w or fx so that they never meet a helper of another test file.

func fxID[K any](t *testing.T, raw string) kernel.ID[K] {
	t.Helper()
	id, err := kernel.ParseID[K](raw)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func fxProp(t *testing.T, id, name string, no int, vt string, class model.ChangeClass) model.Property {
	t.Helper()
	return model.Property{ID: fxID[model.PropertyKind](t, id), AttrNo: no, Name: name, ValueType: fxID[model.ValueTypeKind](t, vt), ChangeClass: class}
}

// fxModel is a machine (no 1) with a serial (open), a number of cpus (restricted) and a boot password (confidential), and a server (no 2)
// below it; and two link types that go from a machine to a machine, one with a number weight.
func fxModel(t *testing.T) pgstore.SchemaModel { return fxModelWith(t, nil) }

// fxModelWith is fxModel with the definitions changed by edit before the registry is made.
func fxModelWith(t *testing.T, edit func(*model.Definitions)) pgstore.SchemaModel {
	t.Helper()
	common := model.Trait{
		ID: fxID[model.TraitKind](t, "tr.common"), Name: "Common",
		Properties: []model.Property{
			fxProp(t, "pr.common.name", "name", 1, "vt.string", model.ChangeSlow),
			fxProp(t, "pr.common.life", "life", 4, "vt.string", model.ChangeDynamic),
		},
	}
	cpus := fxProp(t, "pr.machine.cpus", "cpus", 11, "vt.integer", model.ChangeSlow)
	cpus.Sensitivity = model.SensitivityRestricted
	boot := fxProp(t, "pr.machine.boot", "boot", 12, "vt.string", model.ChangeSlow)
	boot.Sensitivity = model.SensitivityConfidential
	otype := func(id string, no int, name string, props ...model.Property) model.ObjectType {
		return model.ObjectType{ID: fxID[model.ObjectTypeKind](t, id), TypeNo: no, Name: name, Namespace: model.NamespaceStd, Layer: model.LayerHardware,
			Status: model.StatusActive, Properties: props, Traits: []model.TraitID{fxID[model.TraitKind](t, "tr.common")}}
	}
	machine := otype("ot.machine", 1, "Machine", fxProp(t, "pr.machine.serial", "serial", 10, "vt.string", model.ChangeStatic), cpus, boot)
	server := otype("ot.server", 2, "Server", fxProp(t, "pr.server.bay", "bay", 20, "vt.string", model.ChangeSlow))
	server.Parent, server.Traits = machine.ID, nil
	end := model.Endpoint{Kind: model.EndpointType, Ref: "ot.machine"}
	ltype := func(id, name string, meaning model.Meaning, props ...model.Property) model.LinkType {
		return model.LinkType{ID: fxID[model.LinkTypeKind](t, id), Name: name, Namespace: model.NamespaceStd, Meaning: meaning, Status: model.StatusActive,
			Properties: props, Bindings: []model.Binding{{ID: fxID[model.BindingKind](t, "bd."+strings.TrimPrefix(id, "lt.")), From: end, To: end, Cardinality: model.CardManyToMany}}}
	}
	defs := model.Definitions{ModelVersion: 1, Traits: []model.Trait{common}, ObjectTypes: []model.ObjectType{machine, server},
		LinkTypes: []model.LinkType{
			ltype("lt.runs_on", "RUNS_ON", model.MeaningRunsOn, fxProp(t, "pr.runs_on.weight", "weight", 30, "vt.number", model.ChangeSlow)),
			ltype("lt.connected_to", "CONNECTED_TO", model.MeaningConnectedTo)}}
	if edit != nil {
		edit(&defs)
	}
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	search := pgschema.NewSearchSet()
	if reg.HasScopeKeys() {
		if search, err = pgschema.DefaultSearchSet(reg); err != nil {
			t.Fatal(err)
		}
	}
	return pgstore.SchemaModel{Registry: reg, Search: search, WithStats: true}
}

// world is the database and the executor on it.
type world struct {
	t        *testing.T
	pool     *pgconn.Pool
	db       *pgconn.Handle // the write pool, which runs as the superuser of the test server
	exec     *Executor
	audit    *MemoryAudit
	st       *pgstore.Store
	kg       [3]pgstore.SchemaRecord // by KG number: 1 and 2
	token    string
	nextLink int
}

type worldOpts struct {
	pool   pgconn.Config
	config func(*Config)
	// model is the model the KGs are made of (fxModel when nil).
	model func(*testing.T) pgstore.SchemaModel
}

func fxKG(t *testing.T, n int) graph.KGID {
	t.Helper()
	return fxID[graph.KGKind](t, fmt.Sprintf("kg-%016x", n))
}

// newWorld makes the database, two KGs with the same model and the same rows, hardens the database and makes the executor.
func newWorld(t *testing.T, opts ...worldOpts) *world {
	t.Helper()
	var o worldOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	ctx := context.Background()
	o.pool.DSN = pgconn.NewTestDatabase(t)
	st, err := pgstore.Open(ctx, pgstore.Config{DSN: o.pool.DSN})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pool, err := pgconn.Open(ctx, o.pool)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	w := &world{t: t, pool: pool, db: pool.DB(), st: st, audit: NewMemoryAudit(0)}
	for n := 1; n <= 2; n++ {
		made := fxModel
		if o.model != nil {
			made = o.model
		}
		rec, err := st.CreateStorageSchema(ctx, fxKG(t, n), made(t))
		if err != nil {
			t.Fatal(err)
		}
		w.kg[rec.KGNo] = rec
		w.head(rec.KGNo, 5, 5)
		w.row(rec.KGNo, 1, 1, 3, fxDoc("SN-NEW"))
		w.row(rec.KGNo, 2, 2, 1, fxDoc("SN-OPEN", `"20": `+fxEntry(`"bay-1"`)))
		w.row(rec.KGNo, 3, 2, 5, fxDoc("SN-LATE", `"20": `+fxEntry(`"bay-2"`)))
	}
	w.token = w.text(`SELECT token FROM install_token`)
	if err := Harden(ctx, pool.DB()); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Pool: pool, Audit: w.audit}
	if o.config != nil {
		o.config(&cfg)
	}
	if w.exec, err = New(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	return w
}

func fxEntry(value any) string {
	return fmt.Sprintf(`{"v": %v, "g": 0, "b": "configured", "t": "2026-01-01T00:00:00Z", "r": "rec-1"}`, value)
}

func fxDoc(serial string, extra ...string) string {
	parts := []string{`"10": ` + fxEntry(`"`+serial+`"`), `"11": ` + fxEntry(8), `"12": ` + fxEntry(`"boot-secret"`)}
	return "{" + strings.Join(append(parts, extra...), ", ") + "}"
}

// run runs a statement as the superuser of the test server.
func (w *world) run(q string, args ...any) {
	w.t.Helper()
	tx, err := w.db.BeginTx(context.Background(), nil)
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

func (w *world) text(q string, args ...any) string {
	w.t.Helper()
	var s sql.NullString
	if err := w.db.QueryRowContext(context.Background(), q, args...).Scan(&s); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	return s.String
}

func (w *world) count(q string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.db.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (w *world) tbl(kg int64, table string) string {
	return pgschema.Qualified(w.kg[kg].Schema(), table)
}

// head sets the head row of a KG: applied and readable are the change numbers. A KG whose applied number is past its readable one is in
// the middle of a large apply.
func (w *world) head(kg int64, applied, readable int64) {
	w.t.Helper()
	w.run(fmt.Sprintf(`INSERT INTO %[1]s (id, state, hash_sum, input_digest, applied_seq, readable_through, history_floor) VALUES (1, 'serving', '\x00', '\x00', $1, $2, 0)
		ON CONFLICT (id) DO UPDATE SET applied_seq = $1, readable_through = $2`, w.tbl(kg, pgschema.TableHead)), applied, readable)
}

// row puts an object into the registry and the table of its type.
func (w *world) row(kg int64, no, typeNo, seqFrom int, doc string) {
	w.t.Helper()
	w.run(fmt.Sprintf(`INSERT INTO %s (obj_no, ref, type_no, name, min_grade, seq_from) VALUES ($1::bigint, 'ref-'||$1::bigint::text, $2, 'obj'||$1::bigint::text, 0, $3)`,
		w.tbl(kg, pgschema.TableObject)), no, typeNo, seqFrom)
	w.run(fmt.Sprintf(`INSERT INTO %s (obj_no, ref, name, min_grade, doc, content_hash, row_hash, seq_from)
		VALUES ($1::bigint, 'ref-'||$1::bigint::text, 'obj'||$1::bigint::text, 0, $2::jsonb, '\x00', '\x00', $3)`, w.tbl(kg, pgschema.TypeTable(typeNo))), no, doc, seqFrom)
}

// linkTypeNo is the number of a link type of the model by its name.
func (w *world) linkTypeNo(name string) int {
	for _, l := range fxModel(w.t).Registry.LinkTypes() {
		if l.Name == name {
			return l.LinkTypeNo
		}
	}
	w.t.Fatalf("no link type %s", name)
	return 0
}

// link puts a link of a type into a KG. weight is the value of the property weight of RUNS_ON, or negative for none.
func (w *world) link(kg int64, typeName string, src, dst int, weight float64) {
	w.t.Helper()
	w.nextLink++
	doc := `{}`
	if weight >= 0 {
		doc = fmt.Sprintf(`{"30": {"v": %v}}`, weight)
	}
	w.run(fmt.Sprintf(`INSERT INTO %s (link_no, ref, type_no, src, dst, grade, basis, doc, content_hash, row_hash, seq_from)
		VALUES ($1::bigint, 'lnk-'||$1::bigint::text, $2, $3, $4, 'fact', 'configured', $5::jsonb, '\x00', '\x00', 1)`, w.tbl(kg, pgschema.TableLink)),
		w.nextLink+1000*int(kg), w.linkTypeNo(typeName), src, dst, doc)
}

// graph puts the links of the tests of the graph functions into KG 1: ids 1 to 8 are a small world with a cycle, 10 to 17 the world of
// the shortest path. Every id has a machine row, so that a join with the objects finds a name.
func (w *world) graph() {
	for _, id := range []int{4, 5, 6, 7, 8, 10, 11, 12, 13, 14, 15, 16, 17} {
		w.row(1, id, 1, 1, fxDoc(fmt.Sprintf("SN-%d", id)))
	}
	for _, e := range [][2]int{{1, 2}, {2, 3}, {3, 4}, {4, 2}, {1, 5}, {5, 6}, {6, 4}, {7, 8}} {
		w.link(1, "RUNS_ON", e[0], e[1], float64(e[0]))
	}
	for _, e := range [][2]int{{10, 11}, {11, 12}, {12, 13}, {13, 14}, {10, 15}, {15, 14}, {10, 16}, {16, 17}, {17, 14}} {
		w.link(1, "CONNECTED_TO", e[0], e[1], -1)
	}
}

// caller is a person who may write free-form queries.
func person(account string) Caller { return Caller{Account: account, Human: true, AdHoc: true} }

// ask runs a free-form query as a person on KG 1 at the grade.
func (w *world) ask(grade model.Sensitivity, q string, args ...any) (*Result, error) {
	return w.exec.Run(context.Background(), Request{Caller: person("alice"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: grade, SQL: q, Args: args})
}

// saved runs a query as a saved one on the channel.
func (w *world) saved(ch Channel, grade model.Sensitivity, q string, args ...any) (*Result, error) {
	return w.exec.Run(context.Background(), Request{Caller: Caller{Account: "svc"}, Path: PathSaved, Channel: ch, KGNo: 1, Grade: grade, SQL: q, Args: args, SavedID: "saved-1"})
}

// raw runs a statement through the executor without the screen: what the database alone does with it.
func (w *world) raw(grade model.Sensitivity, q string, args ...any) (*Result, error) {
	req := Request{Caller: person("mallory"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: grade, SQL: q, Args: args}
	release, err := w.exec.admit(poolOf(req.Path), req)
	if err != nil {
		return nil, err
	}
	defer release()
	return w.exec.execute(context.Background(), req, &Screened{Text: strings.TrimSpace(q)}, poolOf(req.Path), w.exec.planOf(req))
}

func reasonOf2(err error) Reason {
	if x, ok := err.(*Error); ok {
		return x.Reason
	}
	return ""
}

func (r *Result) strings(col int) []string {
	var out []string
	for _, row := range r.Rows {
		out = append(out, fmt.Sprint(row[col]))
	}
	return out
}

func contextBackground() context.Context { return context.Background() }
