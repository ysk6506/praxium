package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// "model apply" through a server leaves the same organization properties as a direct apply of the same files, for the properties that are added, changed and removed
// (ADR-0252). The server is the real one (the routes, the grades, the approvals, the merge) over a data folder of its own, with made up people. Every helper starts with dse.

// dseAuthn knows the tokens of the people of the test.
type dseAuthn map[string][]access.Role

func (a dseAuthn) Authenticate(token string) (access.Subject, error) {
	roles, ok := a[token]
	if !ok {
		return access.Subject{}, kernel.Errorf(access.CodeTokenInvalid, "the token is not known")
	}
	return access.Subject{Kind: access.SubjectPerson, ID: token, Roles: roles}, nil
}

// dseServe starts the server over a new data folder and gives it with the folder. The author edits and may approve what she wrote (the policy of a test deployment), a second
// person approves, and the admin holds the approver role too: a removal (grade R3) needs two approvals, one given by someone who is an admin and an approver.
func dseServe(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	authn := dseAuthn{
		"author":   {access.RoleViewer, access.RoleEditor, access.RoleApprover, access.RoleModelSteward},
		"approver": {access.RoleViewer, access.RoleApprover, access.RoleModelSteward},
		"writer":   {access.RoleViewer, access.RoleEditor}, "writer2": {access.RoleViewer, access.RoleEditor},
		"admin": {access.RoleViewer, access.RoleEditor, access.RoleApprover, access.RoleModelSteward, access.RoleAdmin},
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	d := deps{clock: clock, ids: kernel.NewSequentialIDs()}
	dir := filepath.Join(t.TempDir(), "defs")
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: authn, Clock: clock, IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.DiscardHandler), Version: "test",
		Changes: changesDesk{dir: dir, d: d, records: &recordsHolder{}}, DefinitionKinds: kindsDesk{dir: dir, d: d}, SoloApproval: true})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	return hs, dir
}

// dseKeys counts the requests of the people of the test, to give each its idempotency key.
var dseKeys int

// dseCall sends a request to the server as a person and gives the status and the data of the answer.
func dseCall(t *testing.T, hs *httptest.Server, who, method, path, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, hs.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+who)
	req.Header.Set("Content-Type", "application/json")
	if method == http.MethodPost {
		dseKeys++
		req.Header.Set("Idempotency-Key", fmt.Sprintf("dse-%s-%06d", who, dseKeys))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	data, _ := out["data"].(map[string]any)
	return resp.StatusCode, data
}

var dseProposal = regexp.MustCompile(`proposal (\S+) is in review`)

// dseWalk gets every proposal the output of the command names approved by two people, one of them the admin, and merged.
func dseWalk(t *testing.T, hs *httptest.Server, out string) int {
	t.Helper()
	ids := dseProposal.FindAllStringSubmatch(out, -1)
	for _, m := range ids {
		st, p := dseCall(t, hs, "author", "GET", "/v1/proposals/"+m[1], "")
		hash, _ := p["content_hash"].(string)
		if st != 200 || hash == "" {
			t.Fatalf("read the proposal %s: %d %v", m[1], st, p)
		}
		for _, who := range []string{"approver", "admin"} {
			if st, p = dseCall(t, hs, who, "POST", "/v1/proposals/"+m[1]+":approve", `{"content_hash":"`+hash+`"}`); st != 200 {
				t.Fatalf("%s approves %s: %d %v", who, m[1], st, p)
			}
			if p["state"] == "approved" {
				break // the grade asked for no more
			}
		}
		st, p = dseCall(t, hs, "admin", "POST", "/v1/proposals/"+m[1]+":merge", `{}`)
		if merged, _ := p["proposal"].(map[string]any); st != 200 || merged["state"] != "merged" || p["changed"] != true {
			t.Fatalf("merge %s: %d %v", m[1], st, p)
		}
	}
	return len(ids)
}

// dseHeld are the organization properties a folder holds, as the stored bodies by the id of their item, and the next number it gives.
func dseHeld(t *testing.T, dir string) (map[string]string, int) {
	t.Helper()
	st, err := openModelState(dir, true, deps{clock: kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)), ids: kernel.NewSequentialIDs()})
	if err != nil {
		t.Fatal(err)
	}
	held := map[string]string{}
	for _, o := range st.stored {
		body, err := o.Body()
		if err != nil {
			t.Fatal(err)
		}
		held[o.ItemID()] = string(body)
	}
	next, err := st.nextNumber()
	if err != nil {
		t.Fatal(err)
	}
	return held, next
}

func dseFile(overlays ...string) string {
	return `{"format":"praxium-org-model","version":1,"overlays":[` + strings.Join(overlays, ",") + `]}`
}

const (
	dseServerAdds = `{"type":"PhysicalServer","properties":[{"name":"org.management_department","value_type":"string","display_names":{"ko":"관리 부서"}},{"name":"org.introduced_year","value_type":"integer"}]}`
	dseServerMore = `{"type":"PhysicalServer","properties":[{"name":"org.management_department","value_type":"string","display_names":{"ko":"관리 부서","en":"Department"}},{"name":"org.introduced_year","value_type":"integer"},{"name":"org.cost_center","value_type":"string"}]}`
	dseSite       = `{"type":"Site","properties":[{"name":"org.site_label","value_type":"string"}]}`
	dseRack       = `{"type":"Rack","properties":[{"name":"org.rack_label","value_type":"string"}]}`
)

// [REQ-1847] [REQ-1903]
// The same two files, the first adding three overlays and the second changing one, adding a property to it and leaving one out, give the same stored organization properties and the
// same next number when they are applied to a folder and when they are applied to a server: the changes of one file are one proposal (ADR-0254), whose grade is the highest of them, so one with a removal waits for the people that grade asks for.
func TestDseApplyOverAServerLeavesWhatADirectApplyLeaves(t *testing.T) {
	d := modelWiring(t)
	direct := filepath.Join(t.TempDir(), "direct")
	hs, served := dseServe(t)
	steps := []struct {
		name, file string
		removes    bool
	}{
		{"add", dseFile(dseServerAdds, dseSite, dseRack), false},
		{"change, add and remove", dseFile(dseServerMore, dseRack), true},
	}
	for _, step := range steps {
		file := writeModelFile(t, step.file)
		if code, out, errOut := modelCmd(t, d, "apply", "-file", file, "-data-dir", direct); code != exitOK {
			t.Fatalf("%s, direct: %d\n%s%s", step.name, code, out, errOut)
		}
		code, out, errOut := modelCmd(t, d, "apply", "-file", file, "-endpoint", hs.URL, "-token", "author")
		if code != exitOK {
			t.Fatalf("%s, over the server: %d\n%s%s", step.name, code, out, errOut)
		}
		if step.removes {
			held, _ := dseHeld(t, served)
			if _, has := held["ov.ot.site"]; !has || !strings.Contains(out, "(one proposal): proposal") || !strings.Contains(out, "risk grade R3") {
				t.Fatalf("a removal waits in review and the overlay stays until it is merged: %v\n%s", held, out)
			}
			if n := dseWalk(t, hs, out); n != 1 {
				t.Fatalf("the proposals that wait: %d\n%s", n, out)
			}
		}
		want, wantNext := dseHeld(t, direct)
		got, gotNext := dseHeld(t, served)
		if !equalHeld(want, got) || wantNext != gotNext {
			t.Fatalf("%s: the folder holds %v (next %d), the server %v (next %d)", step.name, want, wantNext, got, gotNext)
		}
	}
	held, _ := dseHeld(t, served)
	if _, has := held["ov.ot.site"]; has || len(held) != 2 {
		t.Errorf("the overlay the second file leaves out is gone from the server's definitions: %v", held)
	}
	var out bytes.Buffer
	if code := execute([]string{"model", "apply", "-file", writeModelFile(t, steps[1].file), "-endpoint", hs.URL, "-token", "author"}, &out, &out, d); code != exitOK ||
		dseProposal.MatchString(out.String()) {
		t.Errorf("an apply that has nothing to change makes no proposal: %d\n%s", code, out.String())
	}
}

func equalHeld(a, b map[string]string) bool {
	keys := func(m map[string]string) []string {
		var out []string
		for k, v := range m {
			out = append(out, k+"="+v)
		}
		sort.Strings(out)
		return out
	}
	return strings.Join(keys(a), "\n") == strings.Join(keys(b), "\n")
}

// [REQ-1856]
// The same file sent three times through "model apply" leaves one proposal for the file (ADR-0254): the second and the third say "already proposed", use no further property number, and
// what the merge of the one proposal leaves is what one direct apply of the file leaves, down to the numbers and the next number.
func TestDseApplyRunThreeTimesOverAServerLeavesOneProposal(t *testing.T) {
	d := modelWiring(t)
	direct := filepath.Join(t.TempDir(), "direct")
	hs, served := dseServe(t)
	file := writeModelFile(t, dseFile(dseServerAdds, dseSite))
	if code, out, errOut := modelCmd(t, d, "apply", "-file", file, "-data-dir", direct); code != exitOK {
		t.Fatalf("direct: %d\n%s%s", code, out, errOut)
	}
	var first string
	for run := 1; run <= 3; run++ {
		code, out, errOut := modelCmd(t, d, "apply", "-file", file, "-endpoint", hs.URL, "-token", "writer")
		if code != exitOK {
			t.Fatalf("run %d: %d\n%s%s", run, code, out, errOut)
		}
		if run == 1 {
			first = out
			continue
		}
		if strings.Count(out, "already proposed") != 1 || dseProposal.MatchString(out) {
			t.Fatalf("run %d opens a proposal again:\n%s", run, out)
		}
	}
	_, list := dseCall(t, hs, "author", "GET", "/v1/proposals?limit=100", "")
	open := 0
	for _, row := range dseRows(t, hs, "/v1/proposals?limit=100") {
		if row["state"] == "in_review" || row["state"] == "approved" {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("%d proposals are open after three runs, want the one for the file: %v", open, list)
	}
	if n := dseWalk(t, hs, first); n != 1 {
		t.Fatalf("the proposals that wait: %d\n%s", n, first)
	}
	want, wantNext := dseHeld(t, direct)
	got, gotNext := dseHeld(t, served)
	if !equalHeld(want, got) || wantNext != gotNext {
		t.Fatalf("the folder holds %v (next %d), the server %v (next %d)", want, wantNext, got, gotNext)
	}
}

// dseRows gives the rows of a list of the server.
func dseRows(t *testing.T, hs *httptest.Server, path string) []map[string]any {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, hs.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer author")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Data
}

// [REQ-1856]
// The same overlay sent three times to POST /v1/type-overlays is one proposal: the answers after the first name it and say already_proposed, and a person who is another author
// opens one of their own.
func TestDseTheSameOverlaySentThreeTimesToTheRouteIsOneProposal(t *testing.T) {
	hs, _ := dseServe(t)
	var id string
	for run := 1; run <= 3; run++ {
		st, data := dseCall(t, hs, "writer", "POST", "/v1/type-overlays", dseServerAdds)
		if st != http.StatusAccepted && st != http.StatusCreated {
			t.Fatalf("run %d: %d %v", run, st, data)
		}
		got, _ := data["proposal_id"].(string)
		switch {
		case run == 1:
			id = got
			if got == "" || data["already_proposed"] != nil {
				t.Fatalf("the first: %v", data)
			}
		case got != id || data["already_proposed"] != true:
			t.Fatalf("run %d is %v, want the proposal %s again", run, data, id)
		}
	}
	if _, data := dseCall(t, hs, "writer2", "POST", "/v1/type-overlays", dseServerAdds); data["proposal_id"] == id || data["already_proposed"] != nil {
		t.Errorf("another author opens a proposal of their own: %v", data)
	}
}
