package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The routes of the grants, of the audit record, of the switches of the queries and of the hold of the sources of a secret (ADR-0194), over fakes of
// the stores (the identity unit has its own tests of the rules). Every helper and type they add starts with gr. The subjects are made up.

// grStore is a grant store in memory.
type grStore struct {
	mu     sync.Mutex
	grants []access.Grant
	clock  kernel.Clock
	down   error
}

func (s *grStore) GrantsOf(_ context.Context, id string) ([]access.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down != nil {
		return nil, s.down
	}
	var out []access.Grant
	for _, g := range s.grants {
		if g.SubjectID == id {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *grStore) CreateGrant(_ context.Context, actor access.Subject, req access.GrantRequest) (access.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	req, err := access.CheckGrantRequest(access.SubjectPerson, req, s.clock.Now())
	if err != nil {
		return access.Grant{}, err
	}
	g := access.Grant{ID: fmt.Sprintf("g-%04d", len(s.grants)+1), SubjectID: req.SubjectID, SubjectKind: access.SubjectPerson, Role: req.Role, Scope: req.Scope,
		MaxGrade: req.MaxGrade, Reason: req.Reason, GrantedBy: actor.ID, GrantedAt: s.clock.Now(), ExpiresAt: req.ExpiresAt, Delegate: req.Delegate}
	s.grants = append(s.grants, g)
	return g, nil
}

func (s *grStore) find(id string) int {
	for i, g := range s.grants {
		if g.ID == id {
			return i
		}
	}
	return -1
}

func (s *grStore) RevokeGrant(_ context.Context, actor access.Subject, id string) (access.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.find(id)
	switch {
	case i < 0:
		return access.Grant{}, kernel.Errorf(kernel.CodeNotFound, "no grant %s", id)
	case !s.grants[i].RevokedAt.IsZero():
		return access.Grant{}, kernel.Errorf(kernel.CodeConflict, "the grant %s is revoked already", id)
	}
	s.grants[i].RevokedAt, s.grants[i].RevokedBy = s.clock.Now(), actor.ID
	return s.grants[i], nil
}

func (s *grStore) GetGrant(_ context.Context, id string) (access.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.find(id); i >= 0 {
		return s.grants[i], nil
	}
	return access.Grant{}, kernel.Errorf(kernel.CodeNotFound, "no grant %s", id)
}

func (s *grStore) ListGrants(_ context.Context, subject string) ([]access.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []access.Grant
	for _, g := range s.grants {
		if subject == "" || g.SubjectID == subject {
			out = append(out, g)
		}
	}
	return out, nil
}

// grSwitches keeps the switches in memory.
type grSwitches struct {
	mu    sync.Mutex
	items map[string]httpapi.QuerySwitch
	clock kernel.Clock
}

func (s *grSwitches) List(context.Context) ([]httpapi.QuerySwitch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []httpapi.QuerySwitch
	for _, v := range s.items {
		out = append(out, v)
	}
	return out, nil
}

func (s *grSwitches) Off(_ context.Context, by access.Subject, kind, key, reason string) (httpapi.QuerySwitch, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := kind + "_" + key
	if kind == httpapi.SwitchSavedQuery {
		id = "saved_" + key
	}
	v := httpapi.QuerySwitch{ID: id, Kind: kind, Key: key, Reason: reason, By: by.ID, Since: s.clock.Now()}
	s.items[id] = v
	return v, 2, nil
}

func (s *grSwitches) On(_ context.Context, _ access.Subject, id string) (httpapi.QuerySwitch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.items[id]
	if !ok {
		return httpapi.QuerySwitch{}, &httpapi.QuerySwitchMissing{ID: id}
	}
	delete(s.items, id)
	return v, nil
}

// grHolds keeps the holds in memory.
type grHolds struct {
	mu   sync.Mutex
	held map[string][]string
}

func (h *grHolds) Hold(_ context.Context, _ access.Subject, secret string, sources []string, _ string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.held[secret] = sources
	return nil
}

func (h *grHolds) Release(_ context.Context, _ access.Subject, secret string) ([]string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.held[secret]
	delete(h.held, secret)
	return s, nil
}

func (h *grHolds) HeldBy(_ context.Context, secret string) ([]string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.held[secret], nil
}

// grSecrets is the administration of secrets with the list of the sources that refer to a secret.
type grSecrets struct {
	*soSecrets
	refs []string
}

func (s grSecrets) Referrers(context.Context, string) ([]string, error) { return s.refs, nil }

const grValue = "gr-secret-value-9f3c-not-real"

type grEnv struct {
	*dfcEnv
	audit    *access.MemoryAuditLog
	grants   *grStore
	switches *grSwitches
	holds    *grHolds
	clock    *kernel.ManualClock
}

func grNew(t *testing.T, belongs func(definitions.BranchEntry) definitions.Belonging) *grEnv {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	svc, err := definitions.New(definitions.Config{Store: definitions.NewMemoryStore(), Clock: clock, IDs: kernel.NewSequentialIDs()})
	if err != nil {
		t.Fatal(err)
	}
	ch := &httpapi.DefinitionChanges{Svc: svc, Belongs: belongs}
	person := func(roles ...access.Role) dfcWho { return dfcWho{access.SubjectPerson, roles} }
	authn := dfcAuthn{
		"admin": person(access.RoleAdmin), "auditor": person(access.RoleAuditor), "operator": person(access.RoleOperator), "viewer": person(access.RoleViewer),
		"ed1": person(access.RoleEditor), "ap1": person(access.RoleApprover), "ap2": person(access.RoleApprover),
	}
	env := &grEnv{audit: access.NewMemoryAuditLog(0, clock.Now), grants: &grStore{clock: clock}, switches: &grSwitches{items: map[string]httpapi.QuerySwitch{}, clock: clock},
		holds: &grHolds{held: map[string][]string{}}, clock: clock}
	logs := &bytes.Buffer{}
	secrets := grSecrets{soSecrets: &soSecrets{meta: soMeta()}, refs: []string{"src_inventory", "src_orders"}}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: authn, Clock: clock, IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(logs, nil)),
		Version: "test", Changes: httpapi.StaticChanges(ch), Grants: env.grants, Audit: env.audit, QuerySwitches: env.switches, SourceHolds: env.holds, Secrets: secrets,
		SecretRotationDays: 90})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	env.dfcEnv = &dfcEnv{t: t, handler: srv.Handler(), logs: logs, svc: svc, v: contractValidator(t)}
	return env
}

func (e *grEnv) lines(action string) []access.AuditEntry {
	out, err := e.audit.Query(context.Background(), access.AuditQuery{Action: action})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// [REQ-161] [REQ-162] [REQ-1326]
// An administrator gives a role for a scope and takes it back; an auditor reads the grants and nobody else does; the answers fit the contract.
func TestGrantsAreGivenAndTakenBackByAnAdministrator(t *testing.T) {
	e := grNew(t, nil)
	body := `{"subject_id":"ap1","role":"approver","scope":{"kgs":["sales"],"members":[{"kind":"type","id":"order"}]},"max_grade":"restricted","reason":"approves the order type"}`
	if st, _ := e.call("viewer", "POST", "/v1/grants", "", body); st != 403 {
		t.Fatalf("a viewer gives no grant: %d", st)
	}
	if st, _ := e.call("operator", "GET", "/v1/grants", "", ""); st != 403 {
		t.Fatalf("an operator does not read the grants: %d", st)
	}
	st, out := e.call("admin", "POST", "/v1/grants", "/v1/grants", body)
	if st != 201 {
		t.Fatalf("give: %d %v", st, out)
	}
	d := dfcData(out)
	if d["role"] != "approver" || d["max_grade"] != "restricted" || d["state"] != "active" || d["granted_by"] != "admin" {
		t.Fatalf("the grant: %v", d)
	}
	id := dfcStr(d, "id")
	if st, out = e.call("auditor", "GET", "/v1/grants?filter[subject_id][equals]=ap1", "/v1/grants", ""); st != 200 || len(out["data"].([]any)) != 1 {
		t.Fatalf("an auditor reads the grants: %d %v", st, out)
	}
	if st, out = e.call("admin", "POST", "/v1/grants", "", `{"subject_id":"ap1","role":"nonsense"}`); st != 422 {
		t.Fatalf("an unknown role: %d %v", st, out)
	} else if errs, _ := out["errors"].([]any); len(errs) != 1 || !strings.HasPrefix(errs[0].(map[string]any)["message"].(string), "The role must be one of the eight roles: ") || !strings.HasSuffix(errs[0].(map[string]any)["message"].(string), ".") {
		t.Fatalf("the message of an unknown role is a sentence that names the roles: %v", out["errors"])
	}
	if st, out = e.call("admin", "POST", "/v1/grants", "", `{"subject_id":"ap1","role":"admin","scope":{"members":[{"kind":"type","id":"x"}]}}`); st != 422 {
		t.Fatalf("an admin role has no members: %d %v", st, out)
	}
	if st, _ = e.call("viewer", "POST", "/v1/grants/"+id+":revoke", "", ""); st != 403 {
		t.Fatalf("a viewer revokes nothing: %d", st)
	}
	// REQ-1326: a revoke names the tag the grant was read with: none is 428, another is 412, and the grant is read with its tag from its own address
	if st, out = e.call("admin", "POST", "/v1/grants/"+id+":revoke", "", ""); st != 428 || dfcStr(out, "code") != "invalid_input.precondition_required" {
		t.Fatalf("a revoke with no If-Match: %d %v", st, out)
	}
	e.ifMatch = `"stale"`
	if st, out = e.call("admin", "POST", "/v1/grants/"+id+":revoke", "", ""); st != 412 || dfcStr(out, "code") != "conflict.version_mismatch" || dfcStr(out["params"].(map[string]any), "current_etag") != d["etag"] {
		t.Fatalf("a revoke with a stale tag: %d %v", st, out)
	}
	e.ifMatch = ""
	if st, out = e.call("auditor", "GET", "/v1/grants/"+id, "/v1/grants/{grant_id}", ""); st != 200 || dfcData(out)["etag"] != d["etag"] {
		t.Fatalf("a grant is read with its tag: %d %v", st, out)
	}
	if st, _ = e.call("viewer", "GET", "/v1/grants/"+id, "", ""); st != 403 {
		t.Fatalf("a viewer reads no grant: %d", st)
	}
	e.ifMatch, _ = d["etag"].(string)
	st, out = e.call("admin", "POST", "/v1/grants/"+id+":revoke", "/v1/grants/{grant_id}:revoke", "")
	if d = dfcData(out); st != 200 || d["state"] != "revoked" || d["revoked_by"] != "admin" {
		t.Fatalf("revoke: %d %v", st, out)
	}
	if st, _ = e.call("admin", "POST", "/v1/grants/"+id+":revoke", "", ""); st != 412 {
		t.Fatalf("the tag of a revoked grant is not the one it was read with: %d", st)
	}
	e.ifMatch = "*"
	if st, _ = e.call("admin", "POST", "/v1/grants/"+id+":revoke", "", ""); st != 409 {
		t.Fatalf("a revoked grant is revoked once: %d", st)
	}
	if st, _ = e.call("admin", "POST", "/v1/grants/g-nope:revoke", "", ""); st != 404 {
		t.Fatalf("a grant that is not there: %d", st)
	}
	e.ifMatch = ""
}

// [REQ-163] [REQ-221]
// An approver whose grant names a scope approves what is in it and is refused for the rest, and the refusal is a line of the audit record; an approver
// that has no grant approves as before.
func TestAnApproverOfAScopeApprovesOnlyThatScope(t *testing.T) {
	belongs := func(en definitions.BranchEntry) definitions.Belonging {
		return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "type", ID: en.Name}}}
	}
	e := grNew(t, belongs)
	if st, out := e.call("admin", "POST", "/v1/grants", "", `{"subject_id":"ap1","role":"approver","scope":{"members":[{"kind":"type","id":"server"}]}}`); st != 201 {
		t.Fatalf("give: %d %v", st, out)
	}
	_, p1, h1, _ := e.open("ed1", "in-scope", dfcPut("note", "server"))
	e.review("ed1", p1)
	_, p2, h2, _ := e.open("ed1", "out-of-scope", dfcPut("note", "rack"))
	e.review("ed1", p2)
	st, out := e.call("ap1", "POST", "/v1/proposals/"+p2+":approve", "", `{"content_hash":"`+h2+`"}`)
	if st != 403 || dfcStr(out, "code") != "permission.not_in_scope" {
		t.Fatalf("an item out of the scope: %d %v", st, out)
	}
	if lines := e.lines(access.ActionApprovalRefused); len(lines) != 1 || lines[0].Actor != "ap1" || lines[0].Outcome != access.OutcomeDenied {
		t.Fatalf("the refusal is in the record: %+v", lines)
	}
	if st, out = e.call("ap1", "POST", "/v1/proposals/"+p1+":approve", "", `{"content_hash":"`+h1+`"}`); st != 200 {
		t.Fatalf("an item of the scope: %d %v", st, out)
	}
	if st, out = e.call("ap2", "POST", "/v1/proposals/"+p2+":approve", "", `{"content_hash":"`+h2+`"}`); st != 200 {
		t.Fatalf("an approver with no grant approves as before: %d %v", st, out)
	}
}

// [REQ-163]
// An approver whose grants have all been revoked approves nothing, and one whose grants cannot be read is not let through.
func TestAnApproverWithNoActiveGrantApprovesNothing(t *testing.T) {
	belongs := func(en definitions.BranchEntry) definitions.Belonging {
		return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "type", ID: en.Name}}}
	}
	e := grNew(t, belongs)
	_, out := e.call("admin", "POST", "/v1/grants", "", `{"subject_id":"ap1","role":"approver","scope":{"members":[{"kind":"type","id":"server"}]}}`)
	e.ifMatch = "*"
	e.call("admin", "POST", "/v1/grants/"+dfcStr(dfcData(out), "id")+":revoke", "", "")
	e.ifMatch = ""
	_, p, h, _ := e.open("ed1", "x", dfcPut("note", "server"))
	e.review("ed1", p)
	if st, out := e.call("ap1", "POST", "/v1/proposals/"+p+":approve", "", `{"content_hash":"`+h+`"}`); st != 403 || dfcStr(out, "code") != "permission.not_in_scope" {
		t.Fatalf("no active grant: %d %v", st, out)
	}
	e.grants.down = fmt.Errorf("store down")
	if st, out := e.call("ap2", "POST", "/v1/proposals/"+p+":approve", "", `{"content_hash":"`+h+`"}`); st == 200 {
		t.Fatalf("grants that cannot be read let nobody through: %d %v", st, out)
	}
}

// [REQ-586]
// An operator turns a saved query or a statement off and on again; a viewer cannot; both at once or neither is refused; the changes are lines of the record.
func TestAnOperatorTurnsAQueryOffAndOn(t *testing.T) {
	e := grNew(t, nil)
	hash := strings.Repeat("ab", 32)
	if st, _ := e.call("viewer", "POST", "/v1/query-switches", "", `{"saved_query_id":"q1"}`); st != 403 {
		t.Fatalf("a viewer: %d", st)
	}
	st, out := e.call("operator", "POST", "/v1/query-switches", "/v1/query-switches", `{"saved_query_id":"q1","reason":"too slow"}`)
	if d := dfcData(out); st != 201 || d["id"] != "saved_q1" || d["ended_calls"].(float64) != 2 {
		t.Fatalf("off: %d %v", st, out)
	}
	if st, out = e.call("operator", "POST", "/v1/query-switches", "/v1/query-switches", `{"statement_hash":"`+hash+`"}`); st != 201 || dfcStr(dfcData(out), "id") != "statement_"+hash {
		t.Fatalf("a statement: %d %v", st, out)
	}
	for _, bad := range []string{`{}`, `{"saved_query_id":"q1","statement_hash":"` + hash + `"}`, `{"statement_hash":"not-a-hash"}`} {
		if st, out = e.call("operator", "POST", "/v1/query-switches", "", bad); st != 422 {
			t.Fatalf("%s: %d %v", bad, st, out)
		}
	}
	if st, out = e.call("admin", "GET", "/v1/query-switches", "/v1/query-switches", ""); st != 200 || len(out["data"].([]any)) != 2 {
		t.Fatalf("list: %d %v", st, out)
	}
	if st, out = e.call("operator", "POST", "/v1/query-switches/saved_q1:restore", "/v1/query-switches/{switch_id}:restore", ""); st != 200 {
		t.Fatalf("on: %d %v", st, out)
	}
	if st, _ = e.call("operator", "POST", "/v1/query-switches/saved_q1:restore", "", ""); st != 404 {
		t.Fatalf("a switch that is not there: %d", st)
	}
	if got := len(e.lines(access.ActionQuerySwitched)); got != 2 {
		t.Fatalf("lines of the switches: %d", got)
	}
	if got := len(e.lines(access.ActionQueryRestored)); got != 1 {
		t.Fatalf("lines of the restore: %d", got)
	}
}

// [REQ-217] [REQ-210]
// An operator stops every source that uses a leaked secret at once and lets them go again; the answers and the record name the sources and hold no value.
func TestOperatorStopsEverySourceOfALeakedSecret(t *testing.T) {
	e := grNew(t, nil)
	if st, _ := e.call("viewer", "POST", "/v1/secrets/inventory_login:hold-sources", "", `{}`); st != 403 {
		t.Fatalf("a viewer: %d", st)
	}
	st, out := e.call("operator", "POST", "/v1/secrets/inventory_login:hold-sources", "/v1/secrets/{secret_id}:hold-sources", `{"reason":"leaked"}`)
	d := dfcData(out)
	if st != 200 || d["held"] != true || len(d["sources"].([]any)) != 2 {
		t.Fatalf("hold: %d %v", st, out)
	}
	if got, _ := e.holds.HeldBy(context.Background(), "inventory_login"); len(got) != 2 {
		t.Fatalf("the hold is kept: %v", got)
	}
	st, out = e.call("operator", "POST", "/v1/secrets/inventory_login:release-sources", "/v1/secrets/{secret_id}:release-sources", "")
	if d = dfcData(out); st != 200 || d["held"] != false || len(d["sources"].([]any)) != 2 {
		t.Fatalf("release: %d %v", st, out)
	}
	for _, action := range []string{access.ActionSecretSourcesHeld, access.ActionSecretSourcesFreed} {
		lines := e.lines(action)
		if len(lines) != 1 || lines[0].TargetKind != "secret" || lines[0].TargetID != "inventory_login" || lines[0].Actor != "operator" {
			t.Fatalf("%s: %+v", action, lines)
		}
	}
	if all, _ := e.audit.Query(context.Background(), access.AuditQuery{}); strings.Contains(fmt.Sprint(all), grValue) {
		t.Fatal("no value in the record")
	}
}

// [REQ-213]
// The list of secrets says when the version in use is due to be changed, from the age the server is set to watch.
func TestASecretSaysWhenItIsDueToBeChanged(t *testing.T) {
	e := grNew(t, nil)
	rot := func() map[string]any {
		st, out := e.call("operator", "GET", "/v1/secrets/inventory_login", "/v1/secrets/{secret_id}", "")
		if st != 200 {
			t.Fatalf("get: %d %v", st, out)
		}
		r, _ := dfcData(out)["rotation"].(map[string]any)
		return r
	}
	if r := rot(); r["state"] != "ok" {
		t.Fatalf("a new version is ok: %v", r)
	}
	e.clock.Advance(80 * 24 * time.Hour)
	if r := rot(); r["state"] != "due_soon" {
		t.Fatalf("within the warning: %v", r)
	}
	e.clock.Advance(20 * 24 * time.Hour)
	if r := rot(); r["state"] != "overdue" || r["due_at"] == nil {
		t.Fatalf("past the age: %v", r)
	}
}

// [REQ-165]
// A grant with object conditions is given, shown with its conditions, and the conditions are checked.
func TestAGrantWithObjectConditionsIsGivenAndShown(t *testing.T) {
	e := grNew(t, nil)
	body := `{"subject_id":"ap1","role":"viewer","scope":{"kgs":["sales"],"object_conditions":{"org.team":["red-team","blue-team","blue-team"]}},"max_grade":"restricted"}`
	st, out := e.call("admin", "POST", "/v1/grants", "/v1/grants", body)
	if st != 201 {
		t.Fatalf("give: %d %v", st, out)
	}
	d := dfcData(out)
	scope, _ := d["scope"].(map[string]any)
	cond, _ := scope["object_conditions"].(map[string]any)
	values, _ := cond["org.team"].([]any)
	if len(values) != 2 || values[0] != "blue-team" || values[1] != "red-team" {
		t.Fatalf("the conditions are kept, sorted and without repeats: %v", scope)
	}
	if st, out = e.call("auditor", "GET", "/v1/grants?filter[subject_id][equals]=ap1", "/v1/grants", ""); st != 200 || len(out["data"].([]any)) != 1 {
		t.Fatalf("read: %d %v", st, out)
	}
	for name, bad := range map[string]string{
		"an admin with conditions":  `{"subject_id":"ap1","role":"admin","scope":{"object_conditions":{"org.team":["a"]}}}`,
		"a key that is no name":     `{"subject_id":"ap1","role":"viewer","scope":{"object_conditions":{"A b":["a"]}}}`,
		"a key with no value":       `{"subject_id":"ap1","role":"viewer","scope":{"object_conditions":{"org.team":[]}}}`,
		"too many keys":             `{"subject_id":"ap1","role":"viewer","scope":{"object_conditions":{"a":["x"],"b":["x"],"c":["x"],"d":["x"],"e":["x"]}}}`,
		"a value that is no string": `{"subject_id":"ap1","role":"viewer","scope":{"object_conditions":{"org.team":[1]}}}`,
	} {
		if st, out = e.call("admin", "POST", "/v1/grants", "", bad); st != 422 && st != 400 {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
}
