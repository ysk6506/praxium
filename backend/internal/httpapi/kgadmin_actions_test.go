package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// kgaFake is the service of the life of a KG with the checks of the real one given by the test: what a request to delete, a move to the hash key and the approval that
// starts a deletion would be refused for. The methods a test does not call are the nil interface's.
type kgaFake struct {
	httpapi.KGAdmin
	deleteErr, rekeyErr, approveErr error
	deletion                        *httpapi.KGDeletion
}

func (f *kgaFake) HashKey(context.Context, graph.KGID) (httpapi.KGHashKey, error) {
	return httpapi.KGHashKey{Generation: 2}, nil
}
func (f *kgaFake) DeleteRefusal(context.Context, graph.KG) error { return f.deleteErr }
func (f *kgaFake) RekeyRefusal(context.Context, graph.KG) error  { return f.rekeyErr }
func (f *kgaFake) ApprovalRefusal(context.Context, int64) error  { return f.approveErr }
func (f *kgaFake) OpenDeletion(context.Context, graph.KGID) (httpapi.KGDeletion, bool, error) {
	if f.deletion == nil {
		return httpapi.KGDeletion{}, false, nil
	}
	return *f.deletion, true, nil
}
func (f *kgaFake) Deletion(context.Context, int64) (httpapi.KGDeletion, error) {
	return *f.deletion, nil
}
func (f *kgaFake) RequestDeletion(_ context.Context, _ graph.KG, by, _ string) (httpapi.KGDeletion, error) {
	if f.deleteErr != nil {
		return httpapi.KGDeletion{}, f.deleteErr
	}
	return httpapi.KGDeletion{No: 1, State: "awaiting_approval", RequestedBy: by, ContentHash: "h1", RequestedAt: time.Unix(0, 0)}, nil
}
func (f *kgaFake) StartRekey(_ context.Context, kg graph.KG, by string) (httpapi.KGRekey, error) {
	if f.rekeyErr != nil {
		return httpapi.KGRekey{}, f.rekeyErr
	}
	return httpapi.KGRekey{No: 1, KG: kg.ID.String(), State: "running", RequestedBy: by, RequestedAt: time.Unix(0, 0)}, nil
}
func (f *kgaFake) ApproveDeletion(_ context.Context, _ int64, approvals []definitions.Approval, _, execute bool) (httpapi.KGDeletion, error) {
	if execute && f.approveErr != nil {
		return httpapi.KGDeletion{}, f.approveErr
	}
	d := *f.deletion
	d.Approvals = approvals
	return d, nil
}

// kgaWorld is a world whose caller holds the roles, over the fake.
func kgaWorld(t *testing.T, fake *kgaFake, roles ...access.Role) *kgWorld {
	return buildKGWorld(t, kgOptions{kgAdmin: fake}, roles...)
}

func kgaOf(t *testing.T, w *kgWorld, target, action string) map[string]any {
	t.Helper()
	r := w.get(target)
	if r.status != http.StatusOK {
		t.Fatalf("%s: %d %s", target, r.status, r.body)
	}
	actions, _ := r.json(t)["meta"].(map[string]any)["allowed_actions"].([]any)
	for _, a := range actions {
		if m := a.(map[string]any); m["action"] == action {
			return m
		}
	}
	t.Fatalf("%s: no action %s in %s", target, action, r.body)
	return nil
}

// [REQ-1891] [REQ-1893]
// The actions a read of a KG lists (delete, rekey) are what the routes would accept for the role and the state: a caller without the role of the administrator is told so, a
// KG with a run that is not over or a move that goes on says the state, and the call made at once is answered the way the entry says, with the reason in the sentence and the
// ability manage_kgs named for a caller who may not.
func TestKGAdminActionsOfAKGAreWhatTheRoutesWouldAccept(t *testing.T) {
	states := []struct {
		name               string
		deleteErr, rekeyEr error
	}{
		{"free", nil, nil},
		{"a run is not over", kernel.Errorf(kernel.CodeConflict, "run R-000001 of KG main is not over: cancel the runs of the KG, then ask for the deletion"), kernel.Errorf(kernel.CodeConflict, "run R-000001 of KG main is not over: wait for it")},
		{"a move goes on", kernel.Errorf(kernel.CodeConflict, "the KG is being moved to the hash key"), kernel.Errorf(kernel.CodeConflict, "a move of the KG goes on: wait or stop it")},
	}
	for _, st := range states {
		for _, role := range []access.Role{access.RoleViewer, access.RoleAdmin} {
			name := fmt.Sprintf("%s, %s", role, st.name)
			w := kgaWorld(t, &kgaFake{deleteErr: st.deleteErr, rekeyErr: st.rekeyEr}, role)
			del, rekey := kgaOf(t, w, "/v1/kgs/main", "delete"), kgaOf(t, w, "/v1/kgs/main", "rekey")
			wantDel, wantRekey := role == access.RoleAdmin && st.deleteErr == nil, role == access.RoleAdmin && st.rekeyEr == nil
			if del["allowed"] != wantDel || rekey["allowed"] != wantRekey {
				t.Errorf("%s: delete says %v, rekey says %v", name, del, rekey)
			}
			etag := w.get("/v1/kgs/main").header.Get("ETag")
			asked := w.send(sample{method: http.MethodDelete, target: "/v1/kgs/main?confirm=main-kg", body: ""}, true, "If-Match", etag, "Idempotency-Key", "kga-delete-0001")
			started := w.send(sample{method: http.MethodPost, target: "/v1/kgs/main/rekeys", body: `{}`}, true, "Idempotency-Key", "kga-rekey-0001")
			for _, c := range []struct {
				what   string
				says   any
				answer reply
			}{{"the request to delete", del["allowed"], asked}, {"the move", rekey["allowed"], started}} {
				body := c.answer.json(t)
				params, _ := body["params"].(map[string]any)
				switch {
				case c.says == true && c.answer.status != http.StatusAccepted:
					t.Errorf("%s: %s said yes and was answered %d %s", name, c.what, c.answer.status, c.answer.body)
				case c.says == false && role == access.RoleViewer && (c.answer.status != http.StatusForbidden || params["ability"] != string(access.AbilityManageKGs)):
					t.Errorf("%s: %s said no for the role and was answered %d %s", name, c.what, c.answer.status, c.answer.body)
				case c.says == false && role == access.RoleAdmin && (c.answer.status != http.StatusConflict || !strings.Contains(fmt.Sprint(body["detail"]), "run R-000001") && !strings.Contains(fmt.Sprint(body["detail"]), "the KG")):
					t.Errorf("%s: %s said no for the state and was answered %d %s", name, c.what, c.answer.status, c.answer.body)
				}
			}
		}
	}
}

// [REQ-1891]
// The approval of a deletion says yes only to the caller the route takes it from: not the one who asked for it, not one who approved already, not a caller without the
// approver role, and not the approval that would start the deletion of a KG that has a run that is not over. The call made at once is answered the way the entry says.
func TestKGAdminApprovalOfADeletionIsOfferedOnlyWhereTheRouteTakesIt(t *testing.T) {
	admin := func(id string) definitions.Approval {
		return definitions.Approval{By: definitions.Actor{ID: id, Kind: definitions.ActorPerson}, ContentHash: "h1", Roles: []string{"admin"}}
	}
	cases := []struct {
		name      string
		requester string
		approvals []definitions.Approval
		runOpen   bool
		roles     []access.Role
		allowed   bool
		status    int
	}{
		{"another asked, nobody approved", "other", nil, false, []access.Role{access.RoleAdmin, access.RoleApprover}, true, http.StatusOK},
		{"this caller asked", "test-user", nil, false, []access.Role{access.RoleAdmin, access.RoleApprover}, false, http.StatusConflict},
		{"this caller approved already", "other", []definitions.Approval{admin("test-user")}, false, []access.Role{access.RoleAdmin, access.RoleApprover}, false, http.StatusConflict},
		{"a caller who is no approver", "other", nil, false, []access.Role{access.RoleViewer}, false, http.StatusForbidden},
		{"the second approval, no run", "other", []definitions.Approval{admin("second")}, false, []access.Role{access.RoleAdmin, access.RoleApprover}, true, http.StatusAccepted},
		{"the second approval, a run is not over", "other", []definitions.Approval{admin("second")}, true, []access.Role{access.RoleAdmin, access.RoleApprover}, false, http.StatusConflict},
		{"the first approval, a run is not over", "other", nil, true, []access.Role{access.RoleAdmin, access.RoleApprover}, true, http.StatusOK},
	}
	for _, c := range cases {
		fake := &kgaFake{deletion: &httpapi.KGDeletion{No: 1, State: "awaiting_approval", RequestedBy: c.requester, ContentHash: "h1", Approvals: c.approvals, RequestedAt: time.Unix(0, 0)}}
		if c.runOpen {
			fake.approveErr = kernel.Errorf(kernel.CodeConflict, "run R-000001 of KG main is not over, so the deletion is not approved now: cancel the runs of the KG, then approve again")
		}
		w := kgaWorld(t, fake, c.roles...)
		says := kgaOf(t, w, "/v1/kg-deletions/KD-000001", "approve")
		r := w.send(sample{method: http.MethodPost, target: "/v1/kg-deletions/KD-000001:approve", body: `{}`}, true, "Idempotency-Key", "kga-approve-0001")
		if says["allowed"] != c.allowed || r.status != c.status {
			t.Errorf("%s: the read says %v and the approval was answered %d %s, wanted allowed %v and %d", c.name, says, r.status, r.body, c.allowed, c.status)
		}
		if c.status == http.StatusConflict && (r.json(t)["params"].(map[string]any)["message"] == nil && r.json(t)["detail"] == nil) {
			t.Errorf("%s: the refusal says no reason: %s", c.name, r.body)
		}
	}
}
