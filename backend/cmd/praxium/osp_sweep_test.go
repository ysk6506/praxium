package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// ospOpenBranch opens a branch as an earlier run, or a person, could have left it.
func (f *ospFlow) ospOpenBranch(t *testing.T, name string) definitions.Proposal {
	t.Helper()
	_, p, err := f.ospView(t, true).svc.CreateBranch(context.Background(), definitions.CreateBranchInput{Name: name, Actor: definitions.Actor{ID: "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *ospFlow) ospState(t *testing.T, id string) definitions.Proposal {
	t.Helper()
	p, err := f.ospView(t, true).svc.Proposal(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// [REQ-786]
// A run of a command closes the branches that runs of the same command left open for over an hour (by the clock it is
// given) as abandoned. A younger one of the command, one left in review, one of another command and one a person opened
// are left alone and counted in one line.
func TestOspARunClosesWhatItsCommandLeftForOverAnHourAndOnlyThat(t *testing.T) {
	f := ospNew(t)
	old := f.ospOpenBranch(t, "one-shot/model-apply")
	review := f.ospOpenBranch(t, "review/model-apply")
	otherCommand := f.ospOpenBranch(t, "one-shot/ingest-import")
	person := f.ospOpenBranch(t, "rack-owner")
	if _, err := f.clock.Advance(50 * time.Minute); err != nil {
		t.Fatal(err)
	}
	young := f.ospOpenBranch(t, "one-shot/model-apply")
	if _, err := f.clock.Advance(11 * time.Minute); err != nil {
		t.Fatal(err)
	}
	out, err := f.ospApplyFile(t, false, orgModel, modelFlags{})
	if err != nil || !strings.Contains(out, "stored D-1") {
		t.Fatalf("the apply: %v %s", err, out)
	}
	if !strings.Contains(out, "closed 1 proposal(s) that an earlier praxium model apply left open for over an hour (abandoned): "+old.ID) ||
		!strings.Contains(out, "open branches: 4 (1 of them opened by praxium model apply less than an hour ago and left alone") || strings.Contains(out, "warning") {
		t.Errorf("the lines about the branches:\n%s", out)
	}
	if p := f.ospState(t, old.ID); p.State != definitions.ProposalClosed || p.CloseReason != definitions.CloseAbandoned || p.ClosedBy != "cli" {
		t.Errorf("the old one: %+v", p)
	}
	for _, p := range []definitions.Proposal{review, otherCommand, person, young} {
		if got := f.ospState(t, p.ID); got.State != definitions.ProposalDraft {
			t.Errorf("%s is left alone: %+v", p.ID, got)
		}
	}
	// exactly an hour is not over an hour
	if _, err := f.clock.Advance(49 * time.Minute); err != nil {
		t.Fatal(err)
	}
	more := strings.Replace(orgModel, `"properties": [`, ospContract, 1)
	if out, err = f.ospApplyFile(t, false, more, modelFlags{}); err != nil || strings.Contains(out, "closed 1") || f.ospState(t, young.ID).State != definitions.ProposalDraft {
		t.Errorf("a branch of exactly an hour stays: %v %s", err, out)
	}
	// the import closes only its own
	if _, err := f.clock.Advance(time.Minute); err != nil {
		t.Fatal(err)
	}
	out, err = f.ospImport(t, false, writeLedger(t, "org.management_department"), importFlags{})
	if err != nil || !strings.Contains(out, "closed 1 proposal(s) that an earlier praxium ingest import left open for over an hour (abandoned): "+otherCommand.ID) ||
		f.ospState(t, young.ID).State != definitions.ProposalDraft {
		t.Errorf("the import: %v %s", err, out)
	}
}

// [REQ-786]
// Near the limit of open branches every run warns, and the proposal left in review is counted with the others.
func TestOspARunWarnsWhenOpenBranchesComeNearTheLimit(t *testing.T) {
	f := ospNew(t)
	for i := 0; i < definitions.DefaultMaxOpenBranches*4/5; i++ {
		f.ospOpenBranch(t, "a-person")
	}
	out, err := f.ospApplyFile(t, false, orgModel, modelFlags{})
	if err != nil || !strings.Contains(out, "open branches: 80") || !strings.Contains(out, "warning: with this one 81 of at most 100 branches are open") {
		t.Fatalf("near the limit: %v %s", err, out)
	}
	_, err = f.ospApplyFile(t, false, strings.Replace(orgModel, `"properties": [`, ospContract, 1), modelFlags{asJSON: true, review: true})
	if !strings.Contains(errText(err), "waits in review") {
		t.Fatalf("in review: %v", err)
	}
	for i := 0; i < 19; i++ {
		f.ospOpenBranch(t, "a-person")
	}
	_, err = f.ospImport(t, false, writeLedger(t, "org.management_department"), importFlags{})
	if err == nil || !strings.Contains(errText(err), "max_open_branches") {
		t.Fatalf("at the limit the store refuses the branch: %v", err)
	}
}

// [REQ-786]
// The head takes the same content between the reading of the head and the branch: the branch has nothing to merge, so
// it is closed and the run says nothing changed. A close that fails leaves the branch to the next run and says so.
func TestOspABranchWithNothingLeftAndACloseThatFails(t *testing.T) {
	f := ospNew(t)
	f.ospOpenBranch(t, "one-shot/model-apply")
	if _, err := f.clock.Advance(2 * time.Hour); err != nil {
		t.Fatal(err)
	}
	f.store.ospAfter = func(w definitions.Write) bool {
		if len(w.Proposals) != 1 || w.Proposals[0].Proposal.State != definitions.ProposalClosed {
			return false
		}
		if out, err := f.ospApplyFile(t, true, orgModel, modelFlags{message: "other"}); err != nil || !strings.Contains(out, "stored D-1") {
			t.Fatalf("the other writer: %v %s", err, out)
		}
		return true
	}
	out, err := f.ospApplyFile(t, false, orgModel, modelFlags{})
	if err != nil || !strings.Contains(out, "nothing changed: the stored definitions (D-1)") {
		t.Fatalf("nothing left to merge: %v %s", err, out)
	}
	ps, err := f.ospView(t, true).svc.Proposals(context.Background(), definitions.ProposalClosed)
	if err != nil || len(ps) != 2 || ps[1].CloseReason != definitions.CloseAbandoned {
		t.Errorf("the empty one is closed too: %v %+v", err, ps)
	}
	// a refused merge whose close fails as well
	g := ospNew(t)
	g.store.ospRefuse = func(w definitions.Write) error {
		if len(w.Proposals) == 1 && (w.Set != nil || w.Proposals[0].Proposal.State == definitions.ProposalClosed) {
			return kernel.Errorf(kernel.CodeInternal, "the disk is full")
		}
		return nil
	}
	_, err = g.ospApplyFile(t, false, orgModel, modelFlags{})
	if kernel.CodeOf(err) != kernel.CodeInternal || !strings.Contains(errText(err), "could not be closed (the disk is full)") ||
		!strings.Contains(errText(err), "closes it once it is an hour old") {
		t.Fatalf("a close that fails: %v", err)
	}
	if p := g.ospOnly(t, definitions.ProposalApproved); p.ID == "" {
		t.Errorf("the approved proposal stays for the next run")
	}
}

// [REQ-787]
// The check judges a set the way the merge sees it: a property gone against the head is a breaking change, and a body
// the store cannot keep, or an overlay that does not read, stops the laying on before anything else.
func TestOspTheCheckAndTheLayingOnOfChanges(t *testing.T) {
	f := ospNew(t)
	if _, err := f.ospApplyFile(t, false, orgModel, modelFlags{}); err != nil {
		t.Fatal(err)
	}
	// A mapping of a merged set has named the properties, so they cannot just go (ADR-0163).
	rvtUseThenDropIn(t, f.ospView(t, true).svc, "PhysicalServer", "org.management_department", "org.introduced_year")
	st := f.ospView(t, true)
	items, err := st.svc.SetItems(context.Background(), st.head.No)
	if err != nil || len(items) != 1 {
		t.Fatalf("one overlay: %v", err)
	}
	gone := items[0]
	gone.Body = []byte(`{"schema_version":1,"kind":"type_overlay"`)
	err = setCheck{st: st}.judge(context.Background(), []definitions.ResolvedItem{gone})
	if err == nil || !strings.Contains(errText(err), "the item "+gone.ItemID) {
		t.Fatalf("an overlay that does not read is refused with its item: %v", err)
	}
	empty := `{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.physical_server"},"properties":[]}`
	laid, changed, err := layOn(items, []definitions.Change{{ItemID: items[0].ItemID, SchemaVersion: 1, Body: []byte(empty)}})
	if err != nil || !changed || laid[0].Kind != items[0].Kind {
		t.Fatalf("laid: %v %v %+v", err, changed, laid)
	}
	err = setCheck{st: st}.judge(context.Background(), laid)
	if err == nil || !strings.Contains(errText(err), "2 breaking change(s) of the organization properties against D-3") ||
		!strings.Contains(errText(err), "PhysicalServer: org.introduced_year is gone") {
		t.Errorf("properties gone: %v", err)
	}
	if problems := problemsOf(err); len(problems) != 1 || problems[0].Code != string(kernel.CodeInvalidValue) {
		t.Errorf("one problem: %+v", problems)
	}
	if laid, changed, err = layOn(items, []definitions.Change{{ItemID: items[0].ItemID, Remove: true}}); err != nil || !changed || len(laid) != 0 {
		t.Errorf("a removal: %v %v %+v", err, changed, laid)
	}
	if _, _, err = layOn(items, []definitions.Change{{ItemID: "x", Kind: "k", Name: "n", SchemaVersion: 1, Body: []byte(`{"a":1,"a":2}`)}}); err == nil {
		t.Errorf("a key twice cannot be stored")
	}
	if laid, changed, err = layOn(items, []definitions.Change{{ItemID: items[0].ItemID, SchemaVersion: items[0].SchemaVersion, Body: items[0].Body}}); err != nil || changed || len(laid) != 1 {
		t.Errorf("the same content is no change: %v %v", err, changed)
	}
	other := kernel.Errorf(kernel.CodeInternal, "x")
	if problemsOf(nil) != nil || setErrorsInOne(other) != other {
		t.Errorf("no error is no problem, and another error goes through")
	}
}

// [REQ-786]
// The title of a proposal is the message, cut at a whole character to what a title may be; the whole message stays in
// the summary and the set keeps the title; without a message the title is the command.
func TestOspTheTitleOfTheProposal(t *testing.T) {
	long := strings.Repeat("가", 100)
	o := oneShot{command: "model apply", message: "  " + long + "  "}
	if got := o.title(); len(got) > definitions.DefaultMaxNameLen || !strings.HasSuffix(got, "...") || !strings.HasPrefix(long, strings.TrimSuffix(got, "...")) {
		t.Errorf("a long message is cut at a whole character: %d %q", len(got), got)
	}
	if got := (oneShot{command: "ingest run"}).title(); got != "praxium ingest run" {
		t.Errorf("no message: %q", got)
	}
	if got := (oneShot{command: "model apply", message: "short"}).title(); got != "short" {
		t.Errorf("a short message: %q", got)
	}
	if (oneShot{command: "ingest import", review: true}).branchName() != "review/ingest-import" {
		t.Errorf("a branch left in review has a name of its own")
	}
	f := ospNew(t)
	out, err := f.ospApplyFile(t, false, orgModel, modelFlags{message: long})
	if err != nil || !strings.Contains(out, "stored D-1") {
		t.Fatalf("a long message: %v %s", err, out)
	}
	p := f.ospOnly(t, definitions.ProposalMerged)
	if p.Summary != long || p.Title != o.title() || f.ospHead(t).Message != o.title() {
		t.Errorf("the summary keeps the message, the set the title: %+v", p)
	}
}
