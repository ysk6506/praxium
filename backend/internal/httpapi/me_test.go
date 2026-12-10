package httpapi_test

import (
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// GET /v1/me and GET /v1/capabilities (ADR-0224, REQ-1310, REQ-1311). Every name here starts with me.

func meWorld(t *testing.T, grants []access.Grant, roles ...access.Role) *kgWorld {
	t.Helper()
	at := time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)
	store := &grStore{clock: kernel.NewManualClock(at.Add(time.Hour)), grants: grants}
	log, err := events.NewLog(events.Config{Clock: kernel.NewManualClock(at.Add(time.Hour)), Bytes: kernel.NewSeededBytes(4)})
	if err != nil {
		t.Fatal(err)
	}
	return buildKGWorld(t, kgOptions{grants: store, scopeKeys: true, rackLabels: true, events: log}, roles...)
}

func meGrant(id, subject string, role access.Role, scope access.Scope) access.Grant {
	return access.Grant{ID: id, SubjectID: subject, SubjectKind: access.SubjectPerson, Role: role, MaxGrade: access.GradeOpen, Scope: scope,
		GrantedBy: "root", GrantedAt: time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)}
}

// [REQ-1310]
// A caller whose role no grant limits reads the whole deployment; the answer names its roles and abilities, its grade, the features and the version, and it
// fits the contract.
func TestMeTellsWhoTheCallerIsAndWhatItMayDo(t *testing.T) {
	w := meWorld(t, nil, access.RoleViewer)
	r := w.get("/v1/me")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if err := contractValidator(t).ValidateResponse("GET", "/v1/me", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatal(err)
	}
	d := r.json(t)["data"].(map[string]any)
	subject := d["subject"].(map[string]any)
	if subject["id"] != "test-user" || len(subject["roles"].([]any)) != 1 || subject["roles"].([]any)[0] != "viewer" {
		t.Errorf("subject: %v", subject)
	}
	scope := d["scope"].(map[string]any)
	if scope["whole"] != true || len(scope["grants"].([]any)) != 0 || scope["unrestricted_roles"].([]any)[0] != "viewer" {
		t.Errorf("scope: %v", scope)
	}
	if d["grade_ceiling"] != "open" {
		t.Errorf("grade_ceiling = %v", d["grade_ceiling"])
	}
	abilities := map[string]bool{}
	for _, a := range d["abilities"].([]any) {
		abilities[a.(string)] = true
	}
	if !abilities["read"] || abilities["edit_definitions"] || abilities["manage_grants"] {
		t.Errorf("abilities of a viewer: %v", abilities)
	}
	feats := map[string]bool{}
	for _, f := range d["features"].([]any) {
		feats[f.(string)] = true
	}
	if !feats["events"] || !feats["access_management"] || feats["oidc"] {
		t.Errorf("features: %v", feats)
	}
	if d["server"].(map[string]any)["version"] != "test" || d["server"].(map[string]any)["api_version"] != "v1" {
		t.Errorf("server: %v", d["server"])
	}
}

// [REQ-1310]
// A caller with a grant is told the grant it holds: the KGs, the sources, the conditions on the objects and the grade, and the scope is not whole. The grant of
// someone else, a token and the key of the audit are not in the answer.
func TestMeTellsTheGrantsOfTheCallerAndNothingOfAnyoneElse(t *testing.T) {
	w := meWorld(t, []access.Grant{
		meGrant("g-mine", "test-user", access.RoleViewer, access.Scope{KGs: []string{"main"}, Members: []access.Member{{Kind: access.MemberSource, ID: "src_racks"}},
			Conditions: map[string][]string{"domain_scope_label": {"alpha"}}}),
		meGrant("g-other", "someone-else", access.RoleAdmin, access.Scope{}),
	}, access.RoleViewer)
	r := w.get("/v1/me")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	body := string(r.body)
	for _, leak := range []string{"g-other", "someone-else", testToken, "secret", "password"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(leak)) {
			t.Errorf("the answer holds %q: %s", leak, body)
		}
	}
	scope := r.json(t)["data"].(map[string]any)["scope"].(map[string]any)
	if scope["whole"] != false || len(scope["unrestricted_roles"].([]any)) != 0 {
		t.Errorf("scope of a caller of one label: %v", scope)
	}
	grants := scope["grants"].([]any)
	if len(grants) != 1 {
		t.Fatalf("grants: %v", grants)
	}
	g := grants[0].(map[string]any)
	gs := g["scope"].(map[string]any)
	if g["id"] != "g-mine" || g["max_grade"] != "open" || gs["kgs"].([]any)[0] != "main" || gs["sources"].([]any)[0] != "src_racks" ||
		gs["object_conditions"].(map[string]any)["domain_scope_label"].([]any)[0] != "alpha" {
		t.Errorf("grant: %v", g)
	}
}

// [REQ-1310]
// A grant that was revoked or has passed covers nothing: a caller whose only grant ended reads nothing (no grade), and a role that reads nothing has no grade.
func TestMeCountsOnlyTheGrantsThatHoldNow(t *testing.T) {
	ended := meGrant("g-old", "test-user", access.RoleViewer, access.Scope{KGs: []string{"main"}})
	ended.ExpiresAt = time.Date(2030, 1, 2, 2, 30, 0, 0, time.UTC)
	w := meWorld(t, []access.Grant{ended}, access.RoleViewer)
	d := w.get("/v1/me").json(t)["data"].(map[string]any)
	if d["grade_ceiling"] != nil || len(d["scope"].(map[string]any)["grants"].([]any)) != 0 || d["scope"].(map[string]any)["whole"] != false {
		t.Errorf("a caller whose grant has passed: %v", d)
	}
	w = meWorld(t, nil, access.RoleIngester)
	if d := w.get("/v1/me").json(t)["data"].(map[string]any); d["grade_ceiling"] != nil {
		t.Errorf("an ingester reads no data, grade_ceiling = %v", d["grade_ceiling"])
	}
}

// [REQ-1310]
// Without a token the route says 401.
func TestMeWantsAToken(t *testing.T) {
	w := meWorld(t, nil, access.RoleViewer)
	if r := w.do("GET", "/v1/me", false); r.status != 401 {
		t.Errorf("without a token = %d", r.status)
	}
}

// [REQ-1311]
// The capabilities list each feature once, in the order of the ids, with the limits of the ones that are on and what turns on the ones that are off; the events
// carry the numbers of the throttles. It fits the contract and holds no secret.
func TestMeCapabilitiesListTheFeaturesAndTheirLimits(t *testing.T) {
	w := meWorld(t, nil, access.RoleViewer)
	r := w.get("/v1/capabilities")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if err := contractValidator(t).ValidateResponse("GET", "/v1/capabilities", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatal(err)
	}
	d := r.json(t)["data"].(map[string]any)
	if d["api_version"] != "v1" || d["version"] != "test" {
		t.Errorf("versions: %v %v", d["api_version"], d["version"])
	}
	feats := map[string]map[string]any{}
	last := ""
	for _, x := range d["features"].([]any) {
		f := x.(map[string]any)
		id := f["id"].(string)
		if id <= last {
			t.Errorf("the features are not in the order of their ids: %s after %s", id, last)
		}
		last, feats[id] = id, f
	}
	ev := feats["events"]
	if ev == nil || ev["enabled"] != true || ev["limits"].(map[string]any)["retained_events"].(float64) < 1 {
		t.Errorf("events: %v", ev)
	}
	oidc := feats["oidc"]
	if oidc == nil || oidc["enabled"] != false || oidc["needs"].(map[string]any)["flag"] != "-oidc-issuer" {
		t.Errorf("oidc: %v", oidc)
	}
	if feats["stream"]["enabled"] != false || feats["stream"]["needs"] == nil {
		t.Errorf("stream on a server with no ingestion: %v", feats["stream"])
	}
	if strings.Contains(strings.ToLower(string(r.body)), strings.ToLower(testToken)) {
		t.Errorf("the capabilities hold the token")
	}
	if d["limits"].(map[string]any)["max_body_bytes"].(float64) <= 0 {
		t.Errorf("limits: %v", d["limits"])
	}
}
