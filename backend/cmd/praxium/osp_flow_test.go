package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The steps of the one-shot proposal when something happens between them (ADR-0143). The definitions are kept in
// memory and a writer that is not the command changes them at a chosen step, as another process could.

// ospStore is a store of the definitions that can refuse a write (ospRefuse) and calls a hook after a write it made
// (ospAfter, until the hook says it acted).
type ospStore struct {
	definitions.Store
	ospAfter  func(w definitions.Write) bool
	ospRefuse func(w definitions.Write) error
}

// Commit makes the write unless it is refused, then gives it to the hook.
func (s *ospStore) Commit(ctx context.Context, w definitions.Write) error {
	if s.ospRefuse != nil {
		if err := s.ospRefuse(w); err != nil {
			return err
		}
	}
	if err := s.Store.Commit(ctx, w); err != nil {
		return err
	}
	if s.ospAfter != nil && s.ospAfter(w) {
		s.ospAfter = nil
	}
	return nil
}

// ospFlow is a command's view of definitions kept in memory, and the clock of the runs.
type ospFlow struct {
	d     wiring
	clock *kernel.ManualClock
	store *ospStore
}

func ospNew(t *testing.T) *ospFlow {
	t.Helper()
	d := modelWiring(t)
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	d.clock = clock
	return &ospFlow{d: d, clock: clock, store: &ospStore{Store: definitions.NewMemoryStore()}}
}

// ospView is a model state over the store (or, for another writer, the store without its hooks), read now, as a
// command opens a folder.
func (f *ospFlow) ospView(t *testing.T, other bool) *modelState {
	t.Helper()
	var store definitions.Store = f.store
	if other {
		store = f.store.Store
	}
	st, err := standardState(f.d.deps)
	if err != nil {
		t.Fatal(err)
	}
	if st.svc, err = definitions.New(definitions.Config{Store: store, Clock: f.clock, IDs: f.d.ids}); err != nil {
		t.Fatal(err)
	}
	st.dir = "memory"
	head, ok, err := st.svc.Head(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st.head, st.hasHead = head, ok
	if ok {
		if st.stored, err = st.overlaysOf(context.Background(), head.No); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

// ospApplyFile is "model apply" of a file onto the definitions as they are now.
func (f *ospFlow) ospApplyFile(t *testing.T, other bool, file string, flags modelFlags) (string, error) {
	t.Helper()
	st := f.ospView(t, other)
	p, err := planModel(st, []byte(file))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = writeApply(flags, &out, st, p, f.d)
	return out.String(), err
}

// ospImport is "ingest import" of the two files of a ledger onto the definitions as they are now.
func (f *ospFlow) ospImport(t *testing.T, other bool, l ledgerFiles, flags importFlags) (string, error) {
	t.Helper()
	flags.source, flags.mapping = l.source, l.mapping
	_, _, docs, err := readImportFiles(flags, f.d)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_, err = writeImport(flags, &out, f.ospView(t, other), docs, f.d)
	return out.String(), err
}

// ospOnly returns the one proposal in a state.
func (f *ospFlow) ospOnly(t *testing.T, state definitions.ProposalState) definitions.Proposal {
	t.Helper()
	ps, err := f.ospView(t, true).svc.Proposals(context.Background(), state)
	if err != nil || len(ps) != 1 {
		t.Fatalf("one %s proposal: %v %+v", state, err, ps)
	}
	return ps[0]
}

// ospCounter is the next number the ledger gives.
func (f *ospFlow) ospCounter(t *testing.T) int64 {
	t.Helper()
	n, err := f.ospView(t, true).svc.NextNumber(context.Background(), attrCounter, 1)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// ospHead is the head now.
func (f *ospFlow) ospHead(t *testing.T) definitions.Set {
	t.Helper()
	head, _, err := f.ospView(t, true).svc.Head(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return head
}

// ospApproves tells a write that approves a proposal.
func ospApproves(w definitions.Write) bool {
	return len(w.Proposals) == 1 && w.Proposals[0].Proposal.State == definitions.ProposalApproved
}

// ospRewrite replaces a text in a file.
func ospRewrite(t *testing.T, path, old, replacement string) {
	t.Helper()
	text := impReadText(t, path)
	if !strings.Contains(text, old) {
		t.Fatalf("%s has no %q", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(text, old, replacement, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

const (
	ospContract = `"properties": [{"name": "org.contract_no", "value_type": "string"},`
	ospRetire   = `"value_type": "integer", "status": "deprecated"}`
)

// [REQ-786] [REQ-787]
// The head moves under the proposal and touches its item: the merge is refused as stale, the proposal and its branch are
// closed as abandoned, the head is the other writer's, the ledger is as that writer left it, and the command says to
// run again (the words of before); the import says the same of the mapping it changes.
func TestOspAHeadThatMovesUnderTheProposalClosesItAndSaysRunAgain(t *testing.T) {
	f := ospNew(t)
	if _, err := f.ospApplyFile(t, false, orgModel, modelFlags{message: "first"}); err != nil {
		t.Fatal(err)
	}
	f.store.ospAfter = func(w definitions.Write) bool {
		if !ospApproves(w) {
			return false
		}
		retired := strings.Replace(orgModel, `"value_type": "integer"}`, ospRetire, 1)
		if out, err := f.ospApplyFile(t, true, retired, modelFlags{message: "other"}); err != nil || !strings.Contains(out, "stored D-2") {
			t.Fatalf("the other writer: %v %s", err, out)
		}
		return true
	}
	ledgerBefore := f.ospCounter(t)
	_, err := f.ospApplyFile(t, false, strings.Replace(orgModel, `"properties": [`, ospContract, 1), modelFlags{})
	if kernel.CodeOf(err) != kernel.CodeConflict || !strings.Contains(errText(err), "run praxium model check again") ||
		!strings.Contains(errText(err), "stale") || !strings.Contains(errText(err), "is closed (abandoned)") {
		t.Fatalf("a stale merge: %v", err)
	}
	closed := f.ospOnly(t, definitions.ProposalClosed)
	head := f.ospHead(t)
	if closed.CloseReason != definitions.CloseAbandoned || head.No != 2 || head.Message != "other" || f.ospCounter(t) != ledgerBefore {
		t.Errorf("closed %+v, head D-%d %q, counter %d then %d", closed, head.No, head.Message, ledgerBefore, f.ospCounter(t))
	}
	if b, _ := f.ospView(t, true).svc.Branch(context.Background(), closed.BranchID); b.State != definitions.BranchClosed {
		t.Errorf("the branch is closed with its proposal: %+v", b)
	}
	g := ospNew(t)
	if _, err := g.ospApplyFile(t, false, orgModel, modelFlags{}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.ospImport(t, false, writeLedger(t, "org.management_department"), importFlags{}); err != nil {
		t.Fatal(err)
	}
	other := writeLedger(t, "org.management_department")
	ospRewrite(t, other.mapping, `"column":"introduced_year"}`, `"column":"introduced_year","rank":2}`)
	g.store.ospAfter = func(w definitions.Write) bool {
		if !ospApproves(w) {
			return false
		}
		if _, err := g.ospImport(t, true, other, importFlags{message: "other"}); err != nil {
			t.Fatalf("the other writer: %v", err)
		}
		return true
	}
	mine := writeLedger(t, "org.management_department")
	ospRewrite(t, mine.mapping, `"column":"introduced_year"}`, `"column":"introduced_year","rank":1}`)
	if _, err := g.ospImport(t, false, mine, importFlags{}); kernel.CodeOf(err) != kernel.CodeConflict || !strings.Contains(errText(err), "run praxium ingest import again") {
		t.Fatalf("a stale import: %v", err)
	}
	if closed := g.ospOnly(t, definitions.ProposalClosed); closed.CloseReason != definitions.CloseAbandoned || g.ospHead(t).Message != "other" {
		t.Errorf("the import's proposal: %+v", closed)
	}
}

// [REQ-787]
// The check of the merged set refuses what the head became after the proposal was approved: a mapping another writer
// stored still reads the property the proposal deprecates. Nothing is merged, the proposal is closed as rejected with
// the mapping in the reason, and the counter of numbers is not raised: the number the proposal took is given next.
func TestOspTheMergeCheckRefusesTheMergedSetAndGivesNoNumberAway(t *testing.T) {
	f := ospNew(t)
	if _, err := f.ospApplyFile(t, false, orgModel, modelFlags{}); err != nil {
		t.Fatal(err)
	}
	f.store.ospAfter = func(w definitions.Write) bool {
		if !ospApproves(w) {
			return false
		}
		if _, err := f.ospImport(t, true, writeLedger(t, "org.management_department"), importFlags{message: "other"}); err != nil {
			t.Fatalf("the other writer: %v", err)
		}
		return true
	}
	before := f.ospCounter(t)
	retire := strings.Replace(strings.Replace(orgModel, `"value_type": "integer"}`, ospRetire, 1), `"properties": [`, ospContract, 1)
	_, err := f.ospApplyFile(t, false, retire, modelFlags{})
	if !strings.Contains(errText(err), "the merged set failed its check") || !strings.Contains(errText(err), "org.introduced_year is deprecated") ||
		!strings.Contains(errText(err), "is closed (rejected)") {
		t.Fatalf("the merge check: %v", err)
	}
	var failed *definitions.CheckFailedError
	if !errors.As(err, &failed) || len(failed.Problems) == 0 || failed.Problems[0].Code == "" || !strings.HasPrefix(failed.Problems[0].Message, "mapping src_asset_ledger at ") {
		t.Errorf("the problems of the check are kept, one to a mistake: %v", err)
	}
	if closed, head := f.ospOnly(t, definitions.ProposalClosed), f.ospHead(t); closed.CloseReason != definitions.CloseRejected || head.No != 2 || head.Message != "other" {
		t.Errorf("closed %+v at D-%d", closed, head.No)
	}
	if f.ospCounter(t) != before {
		t.Fatalf("the counter went from %d to %d", before, f.ospCounter(t))
	}
	out, err := f.ospApplyFile(t, false, strings.Replace(orgModel, `"properties": [`, ospContract, 1), modelFlags{})
	if err != nil || !strings.Contains(out, "stored D-3") || f.ospCounter(t) != before+1 {
		t.Fatalf("the next property takes the number the refused one took: %v %s %d", err, out, f.ospCounter(t))
	}
}

// [REQ-787]
// A number taken twice: another writer gave the number the proposal took to its own property without raising the
// counter. The model of the merged set does not stand, and the check says so as one problem with the code of the model.
func TestOspTheMergeCheckRefusesANumberGivenTwice(t *testing.T) {
	f := ospNew(t)
	if _, err := f.ospApplyFile(t, false, orgModel, modelFlags{}); err != nil {
		t.Fatal(err)
	}
	const rack = `{"format": "praxium-org-model", "version": 1, "overlays": [{"type": "Rack", "properties": [{"name": "org.row_label", "value_type": "string"}]}]}`
	f.store.ospAfter = func(w definitions.Write) bool {
		if !ospApproves(w) {
			return false
		}
		other := f.ospView(t, true)
		// the writer does not see what the open proposals hold (ADR-0232 gives a number above them): it gives the number of the head and the ledger, which is the
		// one the proposal took
		blind := *other
		blind.svc = nil
		p, err := planModel(&blind, []byte(rack))
		if err != nil || len(p.changed) != 1 {
			t.Fatalf("the rack: %v", err)
		}
		body, err := p.changed[0].Body()
		if err != nil {
			t.Fatal(err)
		}
		_, err = other.svc.Apply(context.Background(), definitions.ApplyInput{ExpectHead: other.head.No, Actor: definitions.Actor{ID: "other"},
			Changes: []definitions.Change{{ItemID: p.changed[0].ItemID(), Kind: "type_overlay", Name: "Rack", SchemaVersion: 1, Body: body}}})
		if err != nil {
			t.Fatal(err)
		}
		return true
	}
	_, err := f.ospApplyFile(t, false, strings.Replace(orgModel, `"properties": [`, ospContract, 1), modelFlags{})
	var failed *definitions.CheckFailedError
	if !errors.As(err, &failed) || len(failed.Problems) != 1 || failed.Problems[0].Code != string(kernel.CodeInvalidValue) ||
		!strings.Contains(failed.Problems[0].Message, "do not fit the model") {
		t.Fatalf("a number twice: %v %+v", err, failed)
	}
}
