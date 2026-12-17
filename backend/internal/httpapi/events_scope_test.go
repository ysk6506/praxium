package httpapi_test

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// ADR-0213: the events go through the same judgement of the KG, the source and the type as the reads do.

// evGrants is a rig whose caller (agent-1, a viewer) is under the grants given.
func evGrants(t *testing.T, grants ...access.Grant) *evRig {
	t.Helper()
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range grants {
		grants[i].SubjectID, grants[i].SubjectKind, grants[i].Role, grants[i].GrantedAt = "agent-1", access.SubjectSystemAccount, access.RoleViewer, at
		if grants[i].ID == "" {
			grants[i].ID = "g-" + itoa(int64(i+1))
		}
	}
	store := &grStore{grants: grants, clock: kernel.NewManualClock(at)}
	return newEvRig(t, func(c *httpapi.Config) { c.Grants = store })
}

func evGrant(scope access.Scope) access.Grant {
	return access.Grant{Scope: scope, MaxGrade: access.GradeOpen}
}

func (r *evRig) ids(target string) []string {
	r.t.Helper()
	status, body := r.page(target)
	if status != 200 {
		r.t.Fatalf("%s answered %d %v", target, status, body)
	}
	return idsOf(r.t, body)
}

// [REQ-1231] An event of a KG that no grant of the caller reaches is not sent, whatever its kind, and the caller whose grant is of the KG gets it.
func TestEventsOfAKGOutOfTheScopeAreLeftOut(t *testing.T) {
	r := evGrants(t, evGrant(access.Scope{KGs: []string{"other-kg"}}))
	r.run(events.KindRunSucceeded, 1, "src_a")
	if got := r.ids("/v1/events"); len(got) != 0 {
		t.Fatalf("a caller with a grant of another KG sees %v", got)
	}
	r = evGrants(t, evGrant(access.Scope{KGs: []string{"kg_main"}}))
	a := r.run(events.KindRunSucceeded, 1, "src_a")
	if got := r.ids("/v1/events"); len(got) != 1 || got[0] != a.ID {
		t.Fatalf("a caller with a grant of the KG sees %v, want %s", got, a.ID)
	}
}

// [REQ-1231] A run event is of a source: the caller whose grant covers other sources only does not get the events of this one, and a grant of a source in the KG
// is enough though it reads no object.
func TestRunEventsAreOfTheSourcesTheCallerMayRead(t *testing.T) {
	r := evGrants(t, evGrant(access.Scope{KGs: []string{"kg_main"}, Members: []access.Member{{Kind: access.MemberSource, ID: "src_a"}}}))
	first := r.run(events.KindRunSucceeded, 1, "src_b")
	a := r.run(events.KindRunSucceeded, 2, "src_a")
	r.run(events.KindRunSucceeded, 3, "src_b")
	got := r.ids("/v1/events")
	if len(got) != 1 || got[0] != a.ID {
		t.Fatalf("the caller sees %v, want the run of src_a only (%s)", got, a.ID)
	}
	_, rd, _ := openStream(t, r, "/v1/events/stream?since="+first.ID)
	if id, _, _, ok := rd.next(t); !ok || id != a.ID {
		t.Fatalf("the stream sent %s, want %s", id, a.ID)
	}
}

// [REQ-1231] A change of a KG with no count says that the KG moved and not what: it goes only to a caller that reads every object of it, since to one that
// reads some types or some rows the word is a sign of what it may not read.
func TestAChangeOfAKGWithNoCountIsForTheReadersOfTheWholeKG(t *testing.T) {
	change := func(r *evRig) events.Event {
		ev, err := r.log.Append(events.KindKGChanged, events.Resource{Type: "kgs", ID: "kg_main"}, "kg_main", map[string]any{"generation": 1, "run_id": kernel.RunRef(1)})
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	r := evGrants(t, evGrant(access.Scope{KGs: []string{"kg_main"}}))
	ev := change(r)
	if got := r.ids("/v1/events?kinds=kg_changed"); len(got) != 1 || got[0] != ev.ID {
		t.Fatalf("a reader of the whole KG sees %v, want %s", got, ev.ID)
	}
	r = evGrants(t, evGrant(access.Scope{KGs: []string{"kg_main"}, Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}))
	change(r)
	if got := r.ids("/v1/events?kinds=kg_changed"); len(got) != 0 {
		t.Fatalf("a reader of some types sees %v of a change that says nothing of which", got)
	}
	r = evGrants(t, evGrant(access.Scope{KGs: []string{"kg_main"}, Conditions: map[string][]string{"domain_scope_label": {"alpha"}}}))
	change(r)
	if got := r.ids("/v1/events?kinds=kg_changed"); len(got) != 0 {
		t.Fatalf("a reader of some rows sees %v", got)
	}
}
