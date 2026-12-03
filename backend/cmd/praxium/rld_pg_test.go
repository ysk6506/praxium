package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the following of the head while a server runs, on PostgreSQL (ADR-0162). The KGs are copies of a template, the stores have no
// query schema, and the period ticks only when the test sends a tick. Every helper and type they add starts with rld.

// rldServer is a development server on PostgreSQL with operators' rights and the folder of the definitions, its wiring and its log.
type rldServer struct {
	endpoint string
	d        wiring
	ticks    chan time.Time
	logged   func() string
	stop     func()
}

// rldServe starts the server; poll is the value of -definitions-poll ("" leaves the default), and its ticks are the test's.
func rldServe(t *testing.T, dsn, dir, poll string) *rldServer {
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
	s := &rldServer{d: d, ticks: make(chan time.Time)}
	d.ticks = func(time.Duration) (<-chan time.Time, func()) { return s.ticks, func() {} }
	errFile, errText := logFile(t)
	s.logged = errText
	args := []string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token", "-dev-roles", "viewer,operator",
		"-store", "postgres", "-store-dsn-file", dsnFile(t, dsn), "-store-data-dir", dir}
	if poll != "" {
		args = append(args, "-definitions-poll", poll)
	}
	done := make(chan int, 1)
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
	s.stop = func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	t.Cleanup(s.stop)
	s.endpoint = "http://" + ln.Addr().String()
	return s
}

// rldStatus is what definitions status says, as JSON.
func (s *rldServer) rldStatus(t *testing.T) definitionsAnswer {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := execute([]string{"definitions", "status", "--endpoint", s.endpoint, "--token", fakeToken, "--json"}, &out, &errOut, s.d); code != exitOK {
		t.Fatalf("definitions status: %d %s", code, errOut.String())
	}
	var st definitionsAnswer
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatalf("definitions status: %v\n%s", err, out.String())
	}
	return st
}

// rldClient runs a command of the client against the server.
func (s *rldServer) rldClient(args ...string) (int, string) {
	var out, errOut bytes.Buffer
	code := execute(append([]string{"--endpoint", s.endpoint, "--token", fakeToken}, args...), &out, &errOut, s.d)
	return code, out.String() + errOut.String()
}

// rldTickOnce sends a tick and returns once the following it made ended: the period takes a tick only when it waits for one, so the
// second is taken once the following of the first ended (the second finds the head it holds and changes nothing more).
func (s *rldServer) rldTickOnce(t *testing.T) {
	t.Helper()
	s.ticks <- time.Unix(0, 0)
	s.ticks <- time.Unix(0, 0)
}

// rldOrgModel is the organization properties of the tests with more properties of the names given.
func rldOrgModel(names ...string) string {
	more := ""
	for _, n := range names {
		more += `, {"name": "` + n + `", "value_type": "string"}`
	}
	return strings.Replace(orgModel, `{"name": "org.introduced_year", "value_type": "integer"}`, `{"name": "org.introduced_year", "value_type": "integer"}`+more, 1)
}

// rldKG is the KG of the status by its name.
func rldKG(t *testing.T, st definitionsAnswer, name string) (setNo int64, state string) {
	t.Helper()
	for _, k := range st.KGs {
		if k.Name == name {
			return k.SetNo, k.State
		}
	}
	t.Fatalf("the status has no KG %s: %+v", name, st.KGs)
	return 0, ""
}

// [REQ-796] [REQ-797] [REQ-373]
// A PostgreSQL server follows what model apply merges without a restart: with -endpoint, apply asks the server to follow and says what it
// holds and the set each KG writes with, and the new property is in the model the routes read at once. Sets merged one after another and
// followed once leave the last one only in the record of the KG. definitions status and the readiness probe say what the server holds, and
// the status says a KG that another moved to a set ahead of the server's.
func TestRldAServerFollowsWhatModelApplyMergesWithoutARestart(t *testing.T) {
	dsn, kg := hldMainKG(t, "rld-apply")
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	s := rldServe(t, dsn, dir, "")
	if st := s.rldStatus(t); st.Store != "file" || st.Held.SetNo != 1 || st.Failure != nil || st.Head == nil || st.Head.SetNo != 1 {
		t.Fatalf("the status after the start: %+v", st)
	}
	code, out, errOut := modelCmd(t, s.d, "apply", "-file", writeModelFile(t, rldOrgModel("org.rld_rack_row")), "-data-dir", dir,
		"-endpoint", s.endpoint, "-token", fakeToken)
	if code != exitOK || !strings.Contains(out, "stored D-2") || !strings.Contains(out, "the server holds D-2") || !strings.Contains(out, "KG main writes with D-2 from change") ||
		!strings.Contains(out, ": followed") {
		t.Fatalf("apply with -endpoint: %d %s%s", code, out, errOut)
	}
	if code, got := s.rldClient("types", "get", "PhysicalServer", "--json"); code != 0 || !strings.Contains(got, `"org.rld_rack_row"`) {
		t.Fatalf("the routes read the new property without a restart: %d %s", code, got)
	}
	for i, name := range []string{"org.rld_a", "org.rld_b", "org.rld_c"} {
		names := []string{"org.rld_rack_row", "org.rld_a", "org.rld_b", "org.rld_c"}[:i+2]
		if code, out, errOut := modelCmd(t, s.d, "apply", "-file", writeModelFile(t, rldOrgModel(names...)), "-data-dir", dir); code != exitOK {
			t.Fatalf("apply %s: %d %s%s", name, code, out, errOut)
		}
	}
	if st := s.rldStatus(t); st.Held.SetNo != 2 {
		t.Fatalf("a server without a period holds D-%d until it is asked", st.Held.SetNo)
	}
	code, out, errOut = modelCmd(t, s.d, "apply", "-file", writeModelFile(t, rldOrgModel("org.rld_rack_row", "org.rld_a", "org.rld_b", "org.rld_c")),
		"-data-dir", dir, "-endpoint", s.endpoint, "-token", fakeToken)
	if code != exitOK || !strings.Contains(out, "nothing changed") || !strings.Contains(out, "the server holds D-5") {
		t.Fatalf("an apply that changes nothing asks the server all the same: %d %s%s", code, out, errOut)
	}
	st, err := pgstore.Open(context.Background(), pgstore.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	events, err := st.DefinitionEvents(context.Background(), kg.ID)
	if err != nil || len(events) != 3 || events[0].SetNo != 1 || events[1].SetNo != 2 || events[2].SetNo != 5 {
		t.Fatalf("the record of the KG keeps the sets it was moved to, the last of three merged at once: %+v %v", events, err)
	}
	status := s.rldStatus(t)
	if no, state := rldKG(t, status, graph.MainAlias); no != 5 || state != "followed" || status.Held.SetNo != 5 {
		t.Errorf("the status of the KG: D-%d %s; the server holds D-%d", no, state, status.Held.SetNo)
	}
	if ready := rldReady(t, s); ready.HeldSetNo != 5 || !ready.HeadFollowed || ready.KGsNotFollowed != 0 {
		t.Errorf("the readiness probe: %+v", ready)
	}
	lease, err := st.AcquireLease(context.Background(), graph.LeaseRequest{KG: kg.ID, Owner: "rld-elsewhere", Semantic: 1, TTL: time.Minute, Now: time.Unix(4000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptDefinitions(context.Background(), graph.AdoptRequest{KG: kg.ID, Lease: lease, SetNo: 9, SetHash: hldBundle(t, 9).setHash,
		ModelHash: events[2].ModelHash, Cause: graph.DefinitionsFollow, Now: time.Unix(4000, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseLease(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	if no, state := rldKG(t, s.rldStatus(t), graph.MainAlias); no != 9 || state != pgstore.ReasonServerBehind {
		t.Errorf("a KG another moved ahead of the server: D-%d %s", no, state)
	}
}

// rldReadiness is what the readiness probe says of the definitions.
type rldReadiness struct {
	HeldSetNo      int64 `json:"held_set_no"`
	HeadFollowed   bool  `json:"head_followed"`
	KGsNotFollowed int   `json:"kgs_not_followed"`
}

func rldReady(t *testing.T, s *rldServer) rldReadiness {
	t.Helper()
	resp, err := http.Get(s.endpoint + "/v1/health/ready")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		Data struct {
			Definitions rldReadiness `json:"definitions"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("the readiness probe: %d %v", resp.StatusCode, err)
	}
	return body.Data.Definitions
}

// [REQ-796] [REQ-797]
// The period follows a set merged while the server runs. A KG whose lease a run holds is left (follow_pending, and the readiness counts it)
// while the rest is held, and a later period moves it once the lease is free, without a change of the head. With -definitions-poll 0 the
// server follows only when it is asked.
func TestRldThePeriodMovesAKGOnceItsLeaseIsFree(t *testing.T) {
	ctx := context.Background()
	dsn, kg := hldMainKG(t, "rld-period")
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	st, _ := hldHeldStore(t, d, dsn, dir)
	s := rldServe(t, dsn, dir, "")
	lease, err := st.AcquireLease(ctx, graph.LeaseRequest{KG: kg.ID, Owner: "run-elsewhere", Semantic: 1, TTL: time.Hour, Now: time.Unix(4000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := modelCmd(t, s.d, "apply", "-file", writeModelFile(t, rldOrgModel("org.rld_rack_row")), "-data-dir", dir); code != exitOK {
		t.Fatalf("apply: %d %s%s", code, out, errOut)
	}
	s.rldTickOnce(t)
	status := s.rldStatus(t)
	if no, state := rldKG(t, status, graph.MainAlias); status.Held.SetNo != 2 || no != 1 || state != pgstore.ReasonFollowPending {
		t.Fatalf("a KG whose lease a run holds: D-%d %s, the server holds D-%d", no, state, status.Held.SetNo)
	}
	if ready := rldReady(t, s); !ready.HeadFollowed || ready.KGsNotFollowed != 1 {
		t.Errorf("the readiness counts the KG left: %+v", ready)
	}
	if err := st.ReleaseLease(ctx, lease); err != nil {
		t.Fatal(err)
	}
	s.rldTickOnce(t)
	status = s.rldStatus(t)
	if no, state := rldKG(t, status, graph.MainAlias); no != 2 || state != "followed" {
		t.Fatalf("the KG once its lease is free: D-%d %s", no, state)
	}
	if ready := rldReady(t, s); ready.KGsNotFollowed != 0 {
		t.Errorf("the readiness after the move: %+v", ready)
	}
	s.stop()

	quiet := rldServe(t, dsn, dir, "0")
	if code, out, errOut := modelCmd(t, quiet.d, "apply", "-file", writeModelFile(t, rldOrgModel("org.rld_rack_row", "org.rld_a")), "-data-dir", dir); code != exitOK {
		t.Fatalf("apply: %d %s%s", code, out, errOut)
	}
	select {
	case quiet.ticks <- time.Unix(0, 0):
		t.Fatal("a server with -definitions-poll 0 takes ticks")
	default:
	}
	if got := quiet.rldStatus(t); got.Held.SetNo != 2 {
		t.Fatalf("a server with -definitions-poll 0 followed a tick: D-%d", got.Held.SetNo)
	}
	if code, got := quiet.rldClient("types", "get", "PhysicalServer", "--json"); code != 0 || strings.Contains(got, `"org.rld_a"`) {
		t.Fatalf("a server with -definitions-poll 0 reads the new property before it is asked: %d", code)
	}
	if code, out, errOut := modelCmd(t, quiet.d, "apply", "-file", writeModelFile(t, rldOrgModel("org.rld_rack_row", "org.rld_a")), "-data-dir", dir,
		"-endpoint", quiet.endpoint, "-token", fakeToken); code != exitOK || !strings.Contains(out, "the server holds D-3") {
		t.Fatalf("a reload of a server with -definitions-poll 0: %d %s%s", code, out, errOut)
	}
}

// [REQ-796] [REQ-797]
// A head that cannot be put together keeps the set the server holds: the routes read with it, the status says why and the readiness that
// the head is not held. A corrected file is followed at the next period.
func TestRldABrokenHeadKeepsTheSetHeldUntilItIsCorrected(t *testing.T) {
	dsn, _ := hldMainKG(t, "rld-broken")
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	s := rldServe(t, dsn, dir, "")
	path := filepath.Join(dir, definitionsfile.FileName)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rldReplace(t, path, []byte(`{"format":"praxium-definitions","vers`))
	s.rldTickOnce(t)
	st := s.rldStatus(t)
	if st.Held.SetNo != 1 || st.Failure == nil || st.Failure.Code != "definitions_unusable" || st.Head != nil {
		t.Fatalf("the status of a broken head: %+v", st)
	}
	if ready := rldReady(t, s); ready.HeadFollowed || ready.HeldSetNo != 1 {
		t.Errorf("the readiness of a broken head: %+v", ready)
	}
	if code, got := s.rldClient("types", "get", "PhysicalServer", "--json"); code != 0 || !strings.Contains(got, `"org.management_department"`) {
		t.Fatalf("the routes read with the set held: %d %s", code, got)
	}
	if text := s.logged(); strings.Count(text, "keeps the definitions it holds") != 1 {
		t.Errorf("the period says the failure once: %s", text)
	}
	rldReplace(t, path, good)
	s.rldTickOnce(t)
	if st := s.rldStatus(t); st.Failure != nil || st.Held.SetNo != 1 || st.Head == nil || st.Head.SetNo != 1 {
		t.Fatalf("the status after the correction: %+v", st)
	}
}

// rldReplace puts a file in place as a write of the definitions does: a temporary file renamed over it.
func rldReplace(t *testing.T, path string, data []byte) {
	t.Helper()
	tmp := path + ".rld"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// [REQ-796] [REQ-795]
// A run goes to its end with the set it took while the server follows another one (ADR-0142 decision 17, ADR-0162). Its KG writes with
// the set of the run and does not move while the run is not over (the record of runs says so to the store), and the store judges the KG by
// the model of that set while the run reads by it: its writes stay open and its lease is given after the server holds the other set, and
// after a period added the model of that set to the shape of the KG. Once the run ends and lets its set go, the KG is judged by the model
// held and waits, and the next period moves it.
func TestRldARunGoesToItsEndWithItsSetWhileTheServerFollowsAnother(t *testing.T) {
	ctx := context.Background()
	dsn, kg := hldMainKG(t, "rld-run")
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	models, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	d.pgModels = models
	h := &holder{}
	st, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Models: h.models})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	f, err := newFollowing(serverPlan{opts: serveOptions{store: storePostgres, storeDataDir: dir}}, d, h, st, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.start(ctx); err != nil {
		t.Fatal(err)
	}
	run := h.now()
	let := h.take(run)
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var no int64
	if err := db.QueryRowContext(ctx, `WITH s AS (INSERT INTO source_state (kg_id, source_id) VALUES ($1, 'src_rld') RETURNING src_no)
		INSERT INTO sync_run (kg_id, src_no, stage, owner, attempt, lease_until) SELECT $1, src_no, 'receiving', 'rld-run', 1, now() + interval '1 hour'
		FROM s RETURNING run_no`, kg.ID.String()).Scan(&no); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sync_run_definitions (run_no, definition_set_no, definition_set_hash) VALUES ($1, $2, $3)`,
		no, run.setNo, run.setHash[:]); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := modelCmd(t, d, "apply", "-file", writeModelFile(t, rldOrgModel("org.rld_rack_row")), "-data-dir", dir); code != exitOK {
		t.Fatalf("apply: %d %s%s", code, out, errOut)
	}
	if out, err := f.followAfter(ctx, false); err != nil || !out.swapped || h.now().setNo != 2 {
		t.Fatalf("the following while the run reads by D-1: %+v %v", out, err)
	}
	if out, err := f.follow(ctx, false); err != nil || len(out.kgs) != 1 || out.kgs[0].moved || out.kgs[0].code != pgstore.ReasonFollowPending {
		t.Fatalf("a period while the run is not over adds to the shape and leaves the KG: %+v %v", out, err)
	}
	rec, err := st.StorageSchema(ctx, kg.ID)
	if err != nil || rec.RegistryHash != h.now().reg.Hash().String() {
		t.Fatalf("the shape of the KG holds the model held: %s %v", rec.RegistryHash, err)
	}
	if err := st.WriteRefusal(ctx, kg.ID); err != nil {
		t.Fatalf("the KG of the run is judged by the model of its set: %v", err)
	}
	lease, err := st.AcquireLease(ctx, graph.LeaseRequest{KG: kg.ID, Owner: "rld-run", Semantic: 1, TTL: time.Minute, Now: time.Unix(4000, 0), DefinitionSetHash: run.setHash})
	if err != nil {
		t.Fatalf("the lease of the run with its set: %v", err)
	}
	if err := st.ReleaseLease(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sync_run SET stage = 'succeeded', ended_at = now() WHERE run_no = $1`, no); err != nil {
		t.Fatal(err)
	}
	let()
	if err := st.WriteRefusal(ctx, kg.ID); pgstore.MismatchReason(err) != pgstore.ReasonFollowPending {
		t.Fatalf("once the run ends the KG is judged by the model held: %v", err)
	}
	if out, err := f.follow(ctx, false); err != nil || len(out.kgs) != 1 || !out.kgs[0].moved {
		t.Fatalf("the period moves the KG left: %+v %v", out, err)
	}
	events, err := st.DefinitionEvents(ctx, kg.ID)
	if err != nil || len(events) != 2 || events[1].SetNo != 2 || st.WriteRefusal(ctx, kg.ID) != nil || len(f.state().left) != 0 {
		t.Fatalf("the KG after the period: %+v %v", events, err)
	}
}
