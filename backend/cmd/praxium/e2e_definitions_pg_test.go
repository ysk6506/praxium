package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The end to end test of the definitions on PostgreSQL (ADR-0167): one server runs from the first step to the last and never starts
// again. What each step does alone is locked by the tests of its own (rld_*, rvt_*, dgr_*); this one holds that the steps go on one
// after another while the same server runs. The server never follows on a period (-definitions-poll 0): only when it is asked. Every
// helper it adds starts with e2e.

// e2eServe starts a development server of operators on the database of the connection string file and the data folder, with the store's
// own model provider (the KGs keep their query schema), and gives it as the reload tests do.
func e2eServe(t *testing.T, dsnFile, dir string) *rldServer {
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
	errFile, errText := logFile(t)
	s := &rldServer{d: d, logged: errText}
	args := []string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token", "-dev-roles", "viewer,operator",
		"-store", "postgres", "-store-dsn-file", dsnFile, "-store-data-dir", dir, "-definitions-poll", "0"}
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

// e2eReload asks the server to follow the head now over REST, as an operator, and gives the set it holds then.
func e2eReload(t *testing.T, s *rldServer, key string) int64 {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.endpoint+"/v1/definitions:reload", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	req.Header.Set("Idempotency-Key", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		Data definitionsAnswer `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || resp.StatusCode != http.StatusOK || body.Data.Failure != nil {
		t.Fatalf("the reload: %d %v %+v", resp.StatusCode, err, body.Data.Failure)
	}
	return body.Data.Held.SetNo
}

// e2eTypeRow is the row of the open type view of the physical server of the asset id, column by column (as JSON text).
func e2eTypeRow(t *testing.T, db *sql.DB, asset string) map[string]json.RawMessage {
	t.Helper()
	var kgNo int64
	if err := db.QueryRow(`SELECT kg_no FROM kg_catalog WHERE name = 'main'`).Scan(&kgNo); err != nil {
		t.Fatal(err)
	}
	view := pgschema.Qualified(pgschema.QuerySchemaName(kgNo, model.SensitivityOpen, false), pgschema.TypeViewName("PhysicalServer"))
	var raw []byte
	if err := db.QueryRow(`SELECT row_to_json(v)::text FROM `+view+` v WHERE name = $1`, asset).Scan(&raw); err != nil {
		t.Fatalf("the type view: %v", err)
	}
	row := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	return row
}

// e2eLedgerToOwner is the ledger whose department column goes to org.rack_owner, without the year: the mapping of a run after the
// revert, which names no deprecated property.
func e2eLedgerToOwner(t *testing.T) ledgerFiles {
	t.Helper()
	l := writeLedger(t, "org.rack_owner")
	text, err := os.ReadFile(l.mapping)
	if err != nil {
		t.Fatal(err)
	}
	cut := strings.Replace(string(text), `,{"attribute":"org.introduced_year","column":"introduced_year"}`, "", 1)
	if cut == string(text) {
		t.Fatal("the mapping of the ledger has no year to take out")
	}
	if err := os.WriteFile(l.mapping, []byte(cut), 0o600); err != nil {
		t.Fatal(err)
	}
	return l
}

// e2eObject is `object get` of the server of the asset id as JSON, read as of the change number given (0: now).
func e2eObject(t *testing.T, s *rldServer, asset string, atSeq string) string {
	t.Helper()
	code, found := s.rldClient("query", "find", "--type", "PhysicalServer", "--attr", "name.equals="+asset, "--json")
	if code != 0 {
		t.Fatalf("find %s: %d %s", asset, code, found)
	}
	args := []string{"object", "get", firstObjectID(t, found), "--json"}
	if atSeq != "" {
		args = append(args, "--at-seq", atSeq)
	}
	code, got := s.rldClient(args...)
	if code != 0 {
		t.Fatalf("object get %s: %d %s", asset, code, got)
	}
	return got
}

// [REQ-816]
// End to end on PostgreSQL while one server runs and never starts again: two organization properties are merged and followed at the
// server's request; a mapping is imported and the ledger ingested, and the values are in REST and in the type view of the query schema;
// a revert to the set before the properties is followed, which marks them deprecated, keeps their values and takes them out of the type
// view; the next run leaves them out of the rows of now and the history keeps them; the revert of the revert gives the properties back
// with the same numbers, and the next run gives the values back under them.
func TestE2eDefinitionsFromAPropertyToTheRevertOfTheRevertWhileOneServerRuns(t *testing.T) {
	d := modelWiring(t)
	dsn := irpNew(t).dsn
	dir := t.TempDir() + "/data"
	if code, out, errOut := modelCmd(t, d, "apply", "-file", rvtOrgFile(t, rvtOwner), "-data-dir", dir, "-m", "first"); code != exitOK || !strings.Contains(out, "stored D-1") {
		t.Fatalf("D-1: %d %s%s", code, out, errOut)
	}
	s := e2eServe(t, dsn, dir)
	if st := s.rldStatus(t); st.Held.SetNo != 1 {
		t.Fatalf("the server starts with D-%d", st.Held.SetNo)
	}

	// Two organization properties, merged and followed at once.
	code, out, errOut := modelCmd(t, s.d, "apply", "-file", rvtOrgFile(t, rvtOwner, rvtDept, rvtYear), "-data-dir", dir, "-endpoint", s.endpoint, "-token", fakeToken)
	if code != exitOK || !strings.Contains(out, "stored D-2") || !strings.Contains(out, "the server holds D-2") {
		t.Fatalf("apply with -endpoint: %d %s%s", code, out, errOut)
	}
	if st := s.rldStatus(t); st.Held.SetNo != 2 || st.Head == nil || st.Head.SetNo != 2 || st.Failure != nil {
		t.Fatalf("the status after the apply: %+v", st)
	}
	numbers := rvtExported(t, d, dir)

	// The mapping imported and the ledger ingested: the values in REST and in the query schema.
	ledger := writeLedger(t, "org.management_department")
	code, out, errOut = impRun(t, d, "-data-dir", dir, "-source", ledger.source, "-mapping", ledger.mapping, "-endpoint", s.endpoint, "-token", fakeToken)
	if code != exitOK || !strings.Contains(out, "stored D-3") || !strings.Contains(out, "the server holds D-3") {
		t.Fatalf("the import: %d %s%s", code, out, errOut)
	}
	if code, out, errOut = rvtIngestInto(t, d, dsn, dir, ledger); code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("the ingestion: %d %s%s", code, out, errOut)
	}
	withMapping := s.rldStatus(t).Held
	db := rvtDB(t, dsn)
	if row := e2eTypeRow(t, db, "SV-3002"); string(row["org.management_department"]) != `"Infra Team 2"` || string(row["org.introduced_year"]) != "2022" {
		t.Fatalf("the type view after the run: %v", row)
	}
	if got := e2eObject(t, s, "SV-3002", ""); !strings.Contains(got, "Infra Team 2") || !strings.Contains(got, "2022") || strings.Contains(got, `"deprecated": true`) {
		t.Fatalf("REST after the run: %s", got)
	}
	before := e2eHeadSeq(t, s)

	// The revert to the set before the properties, followed at the server's request.
	if code, out, errOut = rvtDefs(t, d, "revert", "-to", "D-1", "-data-dir", dir, "-m", "the department and the year were early"); code != exitOK ||
		!strings.Contains(out, "stored D-4") || !strings.Contains(out, "deprecated  PhysicalServer org.introduced_year") {
		t.Fatalf("the revert: %d %s%s", code, out, errOut)
	}
	if held := e2eReload(t, s, "e2e-reload-0001"); held != 4 {
		t.Fatalf("the reload after the revert: D-%d", held)
	}
	if code, got := s.rldClient("types", "get", "PhysicalServer", "--json"); code != 0 || strings.Count(got, `"status": "deprecated"`) != 2 {
		t.Errorf("the type marks both properties deprecated: %d %s", code, got)
	}
	if got := e2eObject(t, s, "SV-3002", ""); !strings.Contains(got, `"deprecated": true`) || !strings.Contains(got, "2022") || !strings.Contains(got, "Infra Team 2") {
		t.Errorf("REST keeps the values marked deprecated: %s", got)
	}
	row := e2eTypeRow(t, db, "SV-3002")
	if _, has := row["org.introduced_year"]; has || row["name"] == nil {
		t.Errorf("the type view leaves the deprecated properties out: %v", row)
	}
	if _, has := row["org.management_department"]; has {
		t.Errorf("the type view leaves the deprecated properties out: %v", row)
	}

	// The next run, whose mapping names neither: the rows of now lose the values and the history keeps them.
	if code, out, errOut = rvtIngestInto(t, d, dsn, dir, e2eLedgerToOwner(t)); code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("the run after the revert: %d %s%s", code, out, errOut)
	}
	if held := e2eReload(t, s, "e2e-reload-0002"); held != 5 {
		t.Fatalf("the reload after the run: D-%d", held)
	}
	if got := e2eObject(t, s, "SV-3002", ""); strings.Contains(got, "org.introduced_year") || strings.Contains(got, "org.management_department") ||
		!strings.Contains(got, "org.rack_owner") {
		t.Errorf("the row of now after the run: %s", got)
	}
	if got := e2eObject(t, s, "SV-3002", before); !strings.Contains(got, "2022") || !strings.Contains(got, "Infra Team 2") {
		t.Errorf("the history keeps the values: %s", got)
	}

	// The revert of the revert gives the properties back with the same numbers, and the next run the values.
	if code, out, errOut = rvtDefs(t, d, "revert", "-to", "D-3", "-data-dir", dir); code != exitOK || !strings.Contains(out, "stored D-6") {
		t.Fatalf("the revert of the revert: %d %s%s", code, out, errOut)
	}
	if held := e2eReload(t, s, "e2e-reload-0003"); held != 6 {
		t.Fatalf("the reload after the revert of the revert: D-%d", held)
	}
	if again := rvtExported(t, d, dir); again["org.management_department"] != numbers["org.management_department"] ||
		again["org.introduced_year"] != numbers["org.introduced_year"] {
		t.Errorf("the same ids and numbers: %v %v", again, numbers)
	}
	if code, out, errOut = rvtIngestInto(t, d, dsn, dir, ledger); code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("the run after the revert of the revert: %d %s%s", code, out, errOut)
	}
	if row := e2eTypeRow(t, db, "SV-3002"); string(row["org.management_department"]) != `"Infra Team 2"` || string(row["org.introduced_year"]) != "2022" {
		t.Errorf("the type view after the revert of the revert: %v", row)
	}
	if got := e2eObject(t, s, "SV-3002", ""); !strings.Contains(got, "2022") || strings.Contains(got, `"deprecated": true`) {
		t.Errorf("REST after the revert of the revert: %s", got)
	}
	st := s.rldStatus(t)
	if no, state := rldKG(t, st, "main"); st.Held.SetNo != 6 || st.Held.SetHash != withMapping.SetHash || st.Failure != nil || no != 6 || state != "followed" {
		t.Errorf("the status at the end: D-%d %s, the KG D-%d %s (the set of the mapping %s)", st.Held.SetNo, st.Held.SetHash, no, state, withMapping.SetHash)
	}
	if n := strings.Count(s.logged(), "praxium api listening"); n != 1 {
		t.Errorf("the server started %d times", n)
	}
}

// e2eHeadSeq is the last applied change number of the KG main, as kg get says it.
func e2eHeadSeq(t *testing.T, s *rldServer) string {
	t.Helper()
	code, got := s.rldClient("kg", "get", "main", "--json")
	var kg struct {
		Head int64 `json:"head_change_seq"`
	}
	if err := json.Unmarshal([]byte(got), &kg); code != 0 || err != nil || kg.Head == 0 {
		t.Fatalf("kg get: %d %v %s", code, err, got)
	}
	return strconv.FormatInt(kg.Head, 10)
}
