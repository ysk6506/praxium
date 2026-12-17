package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of what a server holds of the definitions and of its following of the head at the start, on PostgreSQL (ADR-0152). The
// KGs are copies of a template and the stores have no query schema (TestOnlyModelsWithoutQuerySchema), as nothing here is about it.

// hldServe starts a development server on the PostgreSQL store of dsn with the flags given and returns its client commands, the
// function that stops it, the text it logged and its address.
func hldServe(t *testing.T, dsn string, extra ...string) (client func(args ...string) (int, string, string), stop func(), logged func() string, endpoint string) {
	t.Helper()
	d, listeners, cancel := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
	files := d.env.ReadFile
	d.env.ReadFile = func(path string) ([]byte, error) {
		if data, err := files(path); err == nil {
			return data, nil
		}
		return os.ReadFile(path)
	}
	d.open = systemOpen
	models, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	d.pgModels = models
	errFile, errText := logFile(t)
	done := make(chan int, 1)
	args := append([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token",
		"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn)}, extra...)
	go func() { done <- execute(args, &bytes.Buffer{}, errFile, d) }()
	var ln net.Listener
	select {
	case ln = <-listeners:
	case code := <-done:
		t.Fatalf("the server exited with %d: %s", code, errText())
	case <-time.After(30 * time.Second):
		t.Fatalf("the server did not listen: %s", errText())
	}
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the server did not stop")
		}
	}
	t.Cleanup(stop)
	endpoint = "http://" + ln.Addr().String()
	client = func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := execute(append([]string{"--endpoint", endpoint, "--token", fakeToken}, args...), &out, &errOut, d)
		return code, out.String(), errOut.String()
	}
	return client, stop, errText, endpoint
}

// hldMainKG is a database with the KG main of the standard model, a copy of a template.
func hldMainKG(t *testing.T, key string) (string, graph.KG) {
	t.Helper()
	std := hldStandard(t)
	return pgstore.NewTestDatabaseWithKG(t, true, graph.KG{ID: hldKG(t, "kg-0000000000000d52"), Name: graph.MainAlias, Role: graph.RoleProduction,
		State: graph.StateServing, DefinitionSetHash: std.Hash(), CreatedAt: time.Unix(1000, 0)}, key, nil)
}

// hldHeldStore is a store of dsn that holds the bundle of the folder, as a server of it does, and the bundle.
func hldHeldStore(t *testing.T, d wiring, dsn, dir string) (*pgstore.Store, *held) {
	t.Helper()
	base, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	next := hldRead(t, heldReader{dir: dir, d: d.deps, base: base})
	h := &holder{}
	h.cur.Store(next)
	st, err := pgstore.Open(context.Background(), pgstore.Config{DSN: dsn, Models: h.models})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, next
}

// [REQ-793] [REQ-794]
// A KG made before the model of the server changed (here: organization properties were applied to the folder) follows the set when the
// server starts: its shape is added to and, once its lease is free, the definitions it writes with move to the set, so that it is open for
// writes. The lease of a run is not taken: while another holds it, the start leaves the KG with the reason, and the next start moves it.
func TestHldAtTheStartAKGFollowsTheSetTheServerHoldsAndOpensForWrites(t *testing.T) {
	ctx := context.Background()
	dsn, kg := hldMainKG(t, "hld-follow")
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	st, next := hldHeldStore(t, d, dsn, dir)
	lease, err := st.AcquireLease(ctx, graph.LeaseRequest{KG: kg.ID, Owner: "run-elsewhere", Semantic: 1, TTL: 10 * time.Minute, Now: time.Unix(2000, 0)})
	if err != nil {
		t.Fatal(err)
	}

	client, stop, logged, _ := hldServe(t, dsn, "-store-data-dir", dir)
	if code, out, errOut := client("types", "get", "PhysicalServer", "--json"); code != 0 || !strings.Contains(out, `"org.management_department"`) {
		t.Fatalf("the routes read the model of the set the server holds: %d %s%s", code, out, errOut)
	}
	stop()
	text := logged()
	if !strings.Contains(text, "brought the storage schema of a KG up to this build") || !strings.Contains(text, "left the definitions a KG writes with") ||
		!strings.Contains(text, pgstore.ReasonFollowPending) || strings.Contains(text, "moved a KG") {
		t.Fatalf("the first start adds to the shape and leaves the KG whose lease a run holds: %s", text)
	}
	if events, err := st.DefinitionEvents(ctx, kg.ID); err != nil || len(events) != 0 {
		t.Fatalf("the KG whose lease is held moved: %+v %v", events, err)
	}
	if err := st.WriteRefusal(ctx, kg.ID); pgstore.MismatchReason(err) != pgstore.ReasonFollowPending {
		t.Fatalf("before the move a write of the server waits: %v", err)
	}

	if err := st.ReleaseLease(ctx, lease); err != nil {
		t.Fatal(err)
	}
	_, stop, logged, _ = hldServe(t, dsn, "-store-data-dir", dir)
	stop()
	if text := logged(); strings.Count(text, "moved a KG to the definitions it holds") != 1 || !strings.Contains(text, "D-1") {
		t.Fatalf("the next start moves the KG: %s", text)
	}
	events, err := st.DefinitionEvents(ctx, kg.ID)
	if err != nil || len(events) != 1 || events[0].SetNo != next.setNo || events[0].SetHash != next.setHash || events[0].ModelHash != next.reg.Hash() ||
		events[0].Cause != graph.DefinitionsFollow {
		t.Fatalf("the record of the definitions of the KG: %+v %v; want D-%d %s of the model %s", events, err, next.setNo, next.setHash, next.reg.Hash())
	}
	if err := st.WriteRefusal(ctx, kg.ID); err != nil {
		t.Fatalf("after the move the server writes to the KG: %v", err)
	}
	if got, err := st.GetKG(ctx, graph.MainAlias); err != nil || got.DefinitionSetHash != next.setHash {
		t.Fatalf("the KG writes with %s (%v), want the effective hash %s", got.DefinitionSetHash, err, next.setHash)
	}

	// A KG that writes with a set of a higher number and the same model (another folder moved it on) is not taken back by a start.
	lease, err = st.AcquireLease(ctx, graph.LeaseRequest{KG: kg.ID, Owner: "run-elsewhere", Semantic: 1, TTL: time.Minute, Now: time.Unix(3000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	ahead := graph.AdoptRequest{KG: kg.ID, Lease: lease, SetNo: next.setNo + 8, SetHash: hldBundle(t, 9).setHash, ModelHash: next.reg.Hash(),
		Cause: graph.DefinitionsFollow, Now: time.Unix(3000, 0)}
	if _, err := st.AdoptDefinitions(ctx, ahead); err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseLease(ctx, lease); err != nil {
		t.Fatal(err)
	}
	_, stop, logged, _ = hldServe(t, dsn, "-store-data-dir", dir)
	stop()
	if text := logged(); !strings.Contains(text, "left the definitions a KG writes with") || !strings.Contains(text, pgstore.ReasonServerBehind) {
		t.Fatalf("a start behind the set the KG writes with leaves it: %s", text)
	}
	if events, err := st.DefinitionEvents(ctx, kg.ID); err != nil || len(events) != 2 || events[1].SetNo != ahead.SetNo {
		t.Fatalf("the KG was taken back: %+v %v", events, err)
	}
}

// [REQ-794]
// The store of a server makes a KG from the model of the set the server holds, with the organization properties of the set, when the KG
// is made with the effective hash of that set; with another hash it makes none.
func TestHldTheStoreMakesAKGFromTheSetTheServerHolds(t *testing.T) {
	ctx := context.Background()
	pgconn.TestInParallel(t)
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	st, next := hldHeldStore(t, d, pgconn.NewMigratedTestDatabase(t), dir)
	std := hldStandard(t)
	kg := graph.KG{ID: hldKG(t, "kg-0000000000000d53"), Name: graph.MainAlias, Role: graph.RoleProduction, State: graph.StateBuilding,
		DefinitionSetHash: next.setHash, CreatedAt: time.Unix(1000, 0)}
	if _, err := st.CreateKG(ctx, kg); err != nil {
		t.Fatal(err)
	}
	rec, err := st.StorageSchema(ctx, kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	org := 0
	for _, ty := range rec.Manifest.Types {
		for _, c := range ty.Docs {
			if c.AttrNo >= model.OrgNumberBase {
				org++
			}
		}
	}
	if org != 2 || rec.RegistryHash != next.reg.Hash().String() {
		t.Errorf("the storage schema of the KG has %d places of organization properties and the model %s; want 2 and %s", org, rec.RegistryHash, next.reg.Hash())
	}
	if err := st.WriteRefusal(ctx, kg.ID); err != nil {
		t.Errorf("the server writes to the KG it made: %v", err)
	}
	other := graph.KG{ID: hldKG(t, "kg-0000000000000d54"), Name: "other", Role: graph.RoleTest, State: graph.StateBuilding,
		DefinitionSetHash: std.Hash(), CreatedAt: time.Unix(1000, 0)}
	if _, err := st.CreateKG(ctx, other); err == nil || !strings.Contains(err.Error(), "is not the model the server holds") {
		t.Errorf("a KG of another set: %v", err)
	}
}

// [REQ-793] [REQ-791]
// A KG whose shape conflicts with the model of the server is not read, and REST says why: conflict.kg_schema_mismatch with the reason of
// the store. The start leaves it with the reason and serves.
func TestHldARefusedReadOfAKGSaysItsReasonInREST(t *testing.T) {
	dsn, _ := hldMainKG(t, "hld-conflict")
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	res, err := db.Exec(`UPDATE kg_schema_state SET manifest = jsonb_set(manifest, '{types,0,docs,0,kind}',
		CASE WHEN manifest#>>'{types,0,docs,0,kind}' = 'string' THEN '"integer"'::jsonb ELSE '"string"'::jsonb END)`)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("the shape of the KG was not changed: %d %v", n, err)
	}
	client, _, logged, endpoint := hldServe(t, dsn)
	code, out, errOut := client("query", "find", "--type", "Rack", "--limit", "1")
	if code == 0 || !strings.Contains(errOut, "conflict.kg_schema_mismatch") || !strings.Contains(errOut, "make the KG again from the model") {
		t.Fatalf("the command line says the code and what to do next: %d %s%s", code, out, errOut)
	}
	req, err := http.NewRequest(http.MethodPost, endpoint+"/v1/kgs/main/objects:search", strings.NewReader(`{"object_type":"Rack","limit":1}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var answer struct {
		Error struct {
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		} `json:"error"`
	}
	err = json.NewDecoder(resp.Body).Decode(&answer)
	problem := answer.Error
	if err != nil || resp.StatusCode != http.StatusConflict || problem.Code != "conflict.kg_schema_mismatch" ||
		problem.Params["reason"] != pgstore.ReasonNotAdditive || problem.Params["message"] == "" {
		t.Fatalf("the answer of REST: %d %+v %v", resp.StatusCode, problem, err)
	}
	if text := logged(); !strings.Contains(text, "left the definitions a KG writes with") || !strings.Contains(text, pgstore.ReasonNotAdditive) {
		t.Errorf("the start does not say it left the KG and why: %s", text)
	}
}
