package httpapi_test

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The server that merges the merge queue itself and tells the hook after a merge (REQ-221, REQ-220, REQ-109, ADR-0195). Every helper starts with qd.

func qdNew(t *testing.T, risk func([]definitions.BranchEntry) proposalcheck.Risk, merged func(httpapi.MergedProposal)) (*dfcEnv, *httpapi.Server) {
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
	ch := &httpapi.DefinitionChanges{Svc: svc, Assess: func(_ context.Context, entries []definitions.BranchEntry) (proposalcheck.Risk, error) {
		return risk(entries), nil
	}}
	if merged != nil {
		ch.Merged = func(_ context.Context, m httpapi.MergedProposal) error { merged(m); return nil }
	}
	person := func(roles ...access.Role) dfcWho { return dfcWho{access.SubjectPerson, roles} }
	authn := dfcAuthn{"ed1": person(access.RoleEditor), "ed2": person(access.RoleEditor), "ap1": person(access.RoleApprover),
		"adminap": person(access.RoleApprover, access.RoleAdmin), "viewer": person(access.RoleViewer)}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: authn, Clock: clock, IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test", Changes: httpapi.StaticChanges(ch), AutoMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &dfcEnv{t: t, handler: srv.Handler(), logs: logs, svc: svc, v: contractValidator(t)}, srv
}

// qdGraded gives every change the grade, with the reasons the codes say.
func qdGraded(g proposalcheck.Grade, codes ...string) func([]definitions.BranchEntry) proposalcheck.Risk {
	return func(entries []definitions.BranchEntry) proposalcheck.Risk {
		r := proposalcheck.Risk{Grade: g, KGEffect: true, Types: []string{}, Need: proposalcheck.NeedOf(g)}
		for _, e := range entries {
			for _, c := range codes {
				r.Reasons = append(r.Reasons, proposalcheck.Reason{ItemID: e.ItemID, Kind: e.Kind, Name: e.Name, Op: string(e.Op), Code: c, Grade: g, Message: "the change " + c})
			}
		}
		return r
	}
}

// qdApprove puts a proposal in review and gives it the approvals the grade asks.
func qdApprove(e *dfcEnv, who, proposal, hash string, approvers ...string) {
	e.t.Helper()
	e.review(who, proposal)
	for _, a := range approvers {
		if st, out := e.call(a, "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", `{"content_hash":"`+hash+`"}`); st != 200 {
			e.t.Fatalf("approve as %s: %d %v", a, st, out)
		}
	}
}

// [REQ-221] [REQ-220]
// The server takes the approved proposals in the order of the queue and merges each one that is ready: one that changes an item of a proposal ahead of it waits
// for it and is refused as a conflict after it, one of other items is merged in its turn, the merge is put down to the system, and the hook after a merge is told the grade and
// the entries of each.
func TestQdTheServerMergesTheQueueInItsOrder(t *testing.T) {
	var told []httpapi.MergedProposal
	e, srv := qdNew(t, qdGraded(proposalcheck.R2), func(m httpapi.MergedProposal) { told = append(told, m) })
	_, p1, h1, _ := e.open("ed1", "first", dfcPut("note", "one"))
	_, p2, h2, _ := e.open("ed2", "second", dfcPut("note", "one"))
	_, p3, h3, _ := e.open("ed1", "third", dfcPut("note", "three"))
	qdApprove(e, "ed1", p1, h1, "ap1")
	qdApprove(e, "ed2", p2, h2, "ap1")
	qdApprove(e, "ed1", p3, h3, "ap1")
	out, err := srv.DrainMergeQueue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Merged) != 2 || out.Merged[0] != p1 || out.Merged[1] != p3 {
		t.Fatalf("the first and the third are merged, in the order of the queue: %+v", out)
	}
	if why := out.Waits[p2]; why != "conflicts" {
		t.Fatalf("the second names what the first made: the main line has it now: %+v", out)
	}
	if len(told) != 2 || told[0].Grade != "R2" || told[0].Proposal.ID != p1 || len(told[0].Entries) != 1 || told[0].Entries[0].Name != "one" || told[0].Set.No < 1 {
		t.Fatalf("the hook is told of each merge with its grade: %+v", told)
	}
	if st, o := e.call("ed1", "GET", "/v1/proposals/"+p1, "/v1/proposals/{proposal_id}", ""); st != 200 || dfcStr(dfcData(o), "state") != "merged" {
		t.Fatalf("the proposal is merged: %d %v", st, o)
	}
	if again, err := srv.DrainMergeQueue(context.Background()); err != nil || len(again.Merged) != 0 {
		t.Fatalf("a second turn merges nothing: %+v %v", again, err)
	}
}

// [REQ-221]
// A proposal that has not the approvals its grade asks for is not in the queue, and an approved one that the risk of now asks more of waits.
func TestQdAProposalWaitsForTheApprovalsItsGradeAsks(t *testing.T) {
	e, srv := qdNew(t, qdGraded(proposalcheck.R3), nil)
	_, p1, h1, _ := e.open("ed1", "risky", dfcPut("note", "one"))
	qdApprove(e, "ed1", p1, h1, "ap1")
	if out, err := srv.DrainMergeQueue(context.Background()); err != nil || len(out.Merged) != 0 {
		t.Fatalf("one approval does not make an R3 ready: %+v %v", out, err)
	}
	if st, o := e.call("adminap", "POST", "/v1/proposals/"+p1+":approve", dfcAction+"approve", `{"content_hash":"`+h1+`"}`); st != 200 {
		t.Fatalf("the admin approves: %d %v", st, o)
	}
	if out, err := srv.DrainMergeQueue(context.Background()); err != nil || len(out.Merged) != 1 {
		t.Fatalf("an R3 with an admin is merged: %+v %v", out, err)
	}
}

// [REQ-109]
// A change that breaks compatibility is not merged by the server until its migration is written. The risk is computed again at the merge, so a change that was
// approved before the main line moved can be found to break compatibility at the merge.
func TestQdABreakingChangeWaitsForItsMigration(t *testing.T) {
	breaking := false
	risk := func(entries []definitions.BranchEntry) proposalcheck.Risk {
		if breaking {
			return qdGraded(proposalcheck.R2, proposalcheck.CodePropertyGone)(entries)
		}
		return qdGraded(proposalcheck.R2)(entries)
	}
	e, srv := qdNew(t, risk, nil)
	_, p0, h0, _ := e.open("ed1", "other", dfcPut("note", "other"))
	_, p1, h1, _ := e.open("ed1", "break", dfcPut("note", "one"))
	qdApprove(e, "ed1", p0, h0, "ap1")
	e.review("ed1", p1)
	if st, o := e.call("ed1", "POST", "/v1/proposals/"+p0+":merge", dfcAction+"merge", `{}`); st != 200 {
		t.Fatalf("the first moves the main line: %d %v", st, o)
	}
	breaking = true
	// the risk is computed again when the proposal is approved: a break that shows now is refused until its migration is written
	if st, o := e.call("ap1", "POST", "/v1/proposals/"+p1+":approve", dfcAction+"approve", `{"content_hash":"`+h1+`"}`); st != 409 {
		t.Fatalf("no migration, no approval: %d %v", st, o)
	}
	rat := `{"trigger_ref":"PROB-9","migration":{"summary":"the readers move to the new name first","steps":["move the readers"]}}`
	if st, o := e.call("ed1", "POST", "/v1/proposals/"+p1+":record-rationale", dfcAction+"record-rationale", rat); st != 200 {
		t.Fatalf("record: %d %v", st, o)
	}
	if st, o := e.call("ap1", "POST", "/v1/proposals/"+p1+":approve", dfcAction+"approve", `{"content_hash":"`+h1+`"}`); st != 200 {
		t.Fatalf("with its migration it is approved: %d %v", st, o)
	}
	if out, err := srv.DrainMergeQueue(context.Background()); err != nil || len(out.Merged) != 1 || out.Merged[0] != p1 {
		t.Fatalf("and merged by the server: %+v %v", out, err)
	}
}

// [REQ-109]
// A proposal that was approved before its risk was known to break compatibility is not merged by the server (nor by a person) until its migration is written.
func TestQdAnApprovedChangeThatBreaksAtTheMergeWaitsForItsMigration(t *testing.T) {
	breaking := false
	risk := func(entries []definitions.BranchEntry) proposalcheck.Risk {
		if breaking {
			return qdGraded(proposalcheck.R2, proposalcheck.CodePropertyGone)(entries)
		}
		return qdGraded(proposalcheck.R2)(entries)
	}
	e, srv := qdNew(t, risk, nil)
	_, p0, h0, _ := e.open("ed1", "other", dfcPut("note", "other"))
	_, p1, h1, _ := e.open("ed1", "break", dfcPut("note", "one"))
	qdApprove(e, "ed1", p0, h0, "ap1")
	qdApprove(e, "ed1", p1, h1, "ap1")
	if st, o := e.call("ed1", "POST", "/v1/proposals/"+p0+":merge", dfcAction+"merge", `{}`); st != 200 {
		t.Fatalf("the first moves the main line, so the key of the dry run is another: %d %v", st, o)
	}
	breaking = true
	out, err := srv.DrainMergeQueue(context.Background())
	if err != nil || len(out.Merged) != 0 || out.Waits[p1] != "migration_required" {
		t.Fatalf("no migration, no merge: %+v %v", out, err)
	}
	if st, o := e.call("ed1", "POST", "/v1/proposals/"+p1+":merge", dfcAction+"merge", `{}`); st != 409 {
		t.Fatalf("nor by a person: %d %v", st, o)
	}
}
