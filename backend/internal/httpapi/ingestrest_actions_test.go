package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// irRefusing is the fake service with the checks of a start that the real one makes, which the actions of a read are judged by: what the source says (held, breaker open,
// disabled) and what the KG says (a move going on, a deletion, an apply half done). Start refuses with the same errors.
type irRefusing struct {
	*irFake
	source, kg error
}

func (f *irRefusing) SourceStartRefusal(context.Context, string) error { return f.source }
func (f *irRefusing) KGStartRefusal(context.Context, string) error     { return f.kg }

func (f *irRefusing) Start(ctx context.Context, kg, source string, accept []string) (ingestsvc.RunID, error) {
	if f.source != nil {
		return 0, f.source
	}
	if f.kg != nil {
		return 0, f.kg
	}
	return f.irFake.Start(ctx, kg, source, accept)
}

// [REQ-1898] [REQ-1899]
// The actions a read lists are what the server would accept: for every state of the source and of the KG and every role, the start of the source and the rerun of a run say
// allowed or not, and the call made at once is accepted when they say yes and refused with the status that fits the reason when they say no. A refusal for the state says
// the reason in its sentence, not only in its params.
func TestIngestRestTheActionsOfAReadAreWhatTheServerWouldAccept(t *testing.T) {
	states := []struct {
		name   string
		source error
		kg     error
		reason string
	}{
		{"free", nil, nil, ""},
		{"the source is held", kernel.Errorf(ingestsvc.CodeSourceHeld, "the source is on hold"), nil, "held"},
		{"the breaker is open", kernel.Errorf(ingestsvc.CodeBreakerOpen, "the breaker is open"), nil, "breaker_open"},
		{"the source is disabled", kernel.Errorf(ingestsvc.CodeSourceDisabled, "the source is disabled"), nil, "disabled"},
		{"a move of the KG goes on", nil, ingestsvc.NewKGBusy(ingestsvc.BusyRekey, "moving"), ingestsvc.BusyRekey},
		{"an apply of the KG is half done", nil, ingestsvc.NewKGBusy(ingestsvc.BusyApplyHalfDone, "half done"), ingestsvc.BusyApplyHalfDone},
		{"the KG is being deleted", nil, ingestsvc.NewKGBusy(ingestsvc.BusyDeleting, "deleting"), ingestsvc.BusyDeleting},
	}
	roles := []struct {
		name string
		role access.Role
	}{{"an operator", access.RoleOperator}, {"a viewer", access.RoleViewer}}
	for _, st := range states {
		for _, who := range roles {
			fake := &irRefusing{irFake: irNewFake(), source: st.source, kg: st.kg}
			fake.sources = irSources()
			fake.irPut(irRun(7, "src_inventory", "failed"))
			e := irServer(t, fake, who.role)
			name := who.name + ", " + st.name
			start := actionOf(t, e, "/v1/sources/src_inventory", "start")
			rerun := actionOf(t, e, "/v1/sync-runs/R-000007", "rerun")
			operator := who.role == access.RoleOperator
			// the start of a source says what the source allows (the KG of a start is named by the call), the rerun of a run says what the source and its KG allow
			if wantStart, wantRerun := operator && st.source == nil, operator && st.source == nil && st.kg == nil; start["allowed"] != wantStart || rerun["allowed"] != wantRerun {
				t.Errorf("%s: start says %v, rerun says %v", name, start, rerun)
			}
			for i, call := range []struct {
				target, body string
				says         any
			}{{"/v1/sync-runs", irStartBody, rerun["allowed"]}, {"/v1/sync-runs/R-000007:rerun", `{}`, rerun["allowed"]}} {
				r := e.irPost(call.target, call.body, fmt.Sprintf("key-%08d", i+1))
				params, _ := r.json(t)["params"].(map[string]any)
				switch {
				case call.says == true && r.status != http.StatusAccepted:
					t.Errorf("%s: %s said yes and was answered %d %s", name, call.target, r.status, r.body)
				case call.says == false && !operator && r.status != http.StatusForbidden:
					t.Errorf("%s: %s said no for the role and was answered %d %s", name, call.target, r.status, r.body)
				case call.says == false && operator && (r.status != http.StatusConflict || params["reason"] != st.reason || !strings.Contains(fmt.Sprint(r.json(t)["detail"]), " ") || r.json(t)["fix"] == nil):
					t.Errorf("%s: %s said no for the state and was answered %d %s", name, call.target, r.status, r.body)
				}
			}
		}
	}
}

// actionOf is the entry of an action in the meta of a read.
func actionOf(t *testing.T, e *irEnv, target, name string) map[string]any {
	t.Helper()
	r := e.get(target)
	if r.status != http.StatusOK {
		t.Fatalf("%s: %d %s", target, r.status, r.body)
	}
	actions, _ := r.json(t)["meta"].(map[string]any)["allowed_actions"].([]any)
	for _, a := range actions {
		if m := a.(map[string]any); m["action"] == name {
			return m
		}
	}
	t.Fatalf("%s: no action %s in %s", target, name, r.body)
	return nil
}
