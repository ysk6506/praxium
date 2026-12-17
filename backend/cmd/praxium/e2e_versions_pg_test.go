package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The end to end test of the versions of a KG on PostgreSQL (REQ-130, ADR-0182): a definition changes, a run writes with it, the KG
// seals a new version, and the difference of the two versions is read over REST by the server that ran the whole time. The steps are
// made twice on two databases from nothing, and the versions of both are the same, one by one. Every helper it adds starts with e2ev.

// e2evGet reads a path of the server as a viewer and gives the answer decoded; it fails the test when the status is not the one given.
func e2evGet(t *testing.T, s *rldServer, path string, status int) map[string]any {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, s.endpoint+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || resp.StatusCode != status {
		t.Fatalf("GET %s: %d (wanted %d) %v: %s", path, resp.StatusCode, status, err, raw)
	}
	return out
}

// e2evVersions lists the versions of the KG main as the server gives them: the id and the graph hash of each, oldest first.
func e2evVersions(t *testing.T, s *rldServer) []string {
	t.Helper()
	var out []string
	for _, v := range e2evGet(t, s, "/v1/kgs/main/graph-versions", http.StatusOK)["data"].([]any) {
		v := v.(map[string]any)
		out = append(out, v["kg_version_id"].(string)+" "+v["graph_hash"].(string)+" "+v["definition_set"].(string))
	}
	return out
}

// e2evRun is the whole sequence on a database made new. It gives the versions the KG ends with and the difference that was read.
func e2evRun(t *testing.T) (versions []string, diff map[string]any) {
	t.Helper()
	d := modelWiring(t)
	dsn := irpNew(t).dsn
	dir := t.TempDir() + "/data"
	if code, out, errOut := modelCmd(t, d, "apply", "-file", rvtOrgFile(t, rvtOwner), "-data-dir", dir, "-m", "first"); code != exitOK || !strings.Contains(out, "stored D-1") {
		t.Fatalf("D-1: %d %s%s", code, out, errOut)
	}
	s := e2eServe(t, dsn, dir)

	// The definitions change and a run writes with them: the first version.
	if code, out, errOut := modelCmd(t, s.d, "apply", "-file", rvtOrgFile(t, rvtOwner, rvtDept, rvtYear), "-data-dir", dir, "-endpoint", s.endpoint, "-token", fakeToken); code != exitOK || !strings.Contains(out, "stored D-2") {
		t.Fatalf("D-2: %d %s%s", code, out, errOut)
	}
	ledger := writeLedger(t, "org.management_department")
	if code, out, errOut := impRun(t, d, "-data-dir", dir, "-source", ledger.source, "-mapping", ledger.mapping, "-endpoint", s.endpoint, "-token", fakeToken); code != exitOK || !strings.Contains(out, "stored D-3") {
		t.Fatalf("the import: %d %s%s", code, out, errOut)
	}
	if code, out, errOut := rvtIngestInto(t, d, dsn, dir, ledger); code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("the first run: %d %s%s", code, out, errOut)
	}
	first := e2evVersions(t, s)
	if len(first) == 0 {
		t.Fatal("the first run sealed no version")
	}

	// The definitions go back to the set before the properties and the next run writes with it: a new version.
	if code, out, errOut := rvtDefs(t, d, "revert", "-to", "D-1", "-data-dir", dir, "-m", "back"); code != exitOK || !strings.Contains(out, "stored D-4") {
		t.Fatalf("the revert: %d %s%s", code, out, errOut)
	}
	if held := e2eReload(t, s, "e2ev-reload-0001"); held != 4 {
		t.Fatalf("the reload: D-%d", held)
	}
	if code, out, errOut := rvtIngestInto(t, d, dsn, dir, e2eLedgerToOwner(t)); code != exitOK || !strings.Contains(out, "end=succeeded") {
		t.Fatalf("the second run: %d %s%s", code, out, errOut)
	}
	versions = e2evVersions(t, s)
	if len(versions) <= len(first) {
		t.Fatalf("the second run sealed no new version: %d then %d", len(first), len(versions))
	}
	from, to := strings.Fields(first[len(first)-1])[0], strings.Fields(versions[len(versions)-1])[0]
	diff = e2evGet(t, s, "/v1/kgs/main/graph-versions/"+from+"/diff/"+to, http.StatusOK)
	if same := e2evGet(t, s, "/v1/kgs/main/graph-versions/"+to+"/diff/"+to, http.StatusOK)["meta"].(map[string]any)["result_complete"].(map[string]any)["total"]; same != 0.0 {
		t.Errorf("a version against itself differs in %v", same)
	}
	return versions, diff
}

// [REQ-130] [REQ-1940]
// A definition change, a run, the version it seals and the difference to the version before, over REST on PostgreSQL: the servers of
// the ledger lost the two properties of the department and the year and got the rack owner, with the values before and after; the
// difference was read from versions that carry different definition sets; and the same steps on a second database give the same
// versions (ids and graph hashes), one by one.
func TestE2eVersionsADefinitionChangeARunTheNewVersionAndTheDifference(t *testing.T) {
	pgconn.TestInParallel(t)
	// the sequence is made twice on two databases from nothing: the two sequences share nothing, so they run beside each other (ADR-0257)
	var runs [2]struct {
		versions []string
		diff     map[string]any
	}
	t.Run("two databases", func(t *testing.T) {
		for i := range runs {
			t.Run(fmt.Sprintf("database %d", i+1), func(t *testing.T) {
				t.Parallel()
				runs[i].versions, runs[i].diff = e2evRun(t)
			})
		}
	})
	if t.Failed() {
		return
	}
	versions, diff := runs[0].versions, runs[0].diff
	items := diff["data"].([]any)
	counts := diff["meta"].(map[string]any)["counts"].(map[string]any)["objects"].(map[string]any)
	if counts["changed"].(float64) < 1 || counts["added"] != 0.0 || counts["retired"] != 0.0 {
		t.Fatalf("what the objects did: %v", counts)
	}
	changes := map[string]map[string]any{}
	for _, it := range items {
		if it.(map[string]any)["display_name"] != "SV-3002" {
			continue
		}
		for _, a := range it.(map[string]any)["attributes"].([]any) {
			changes[a.(map[string]any)["name"].(string)] = a.(map[string]any)
		}
	}
	if dept := changes["org.management_department"]; dept == nil || dept["change"] != "removed" || dept["before"] != "Infra Team 2" || dept["after"] != nil {
		t.Errorf("the department: %v", dept)
	}
	if year := changes["org.introduced_year"]; year == nil || year["change"] != "removed" || year["before"] != 2022.0 {
		t.Errorf("the year: %v", year)
	}
	if owner := changes["org.rack_owner"]; owner == nil || owner["change"] != "added" || owner["after"] != "Infra Team 2" {
		t.Errorf("the rack owner: %v", owner)
	}
	if from, to := diff["meta"].(map[string]any)["from"].(map[string]any), diff["meta"].(map[string]any)["to"].(map[string]any); from["kg_version_id"] == to["kg_version_id"] || from["change_seq"].(float64) >= to["change_seq"].(float64) {
		t.Errorf("the two sides: %v %v", from, to)
	}
	again := runs[1].versions
	if strings.Join(again, "\n") != strings.Join(versions, "\n") {
		t.Errorf("the same steps on a second database give other versions:\n%s\n%s", strings.Join(versions, "\n"), strings.Join(again, "\n"))
	}
}
