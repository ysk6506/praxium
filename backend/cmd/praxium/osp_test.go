package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The tests of the one-shot proposal through the command line (ADR-0143). The definitions are made up.

// ospOpen opens the definitions of a folder for reading, as a test looks at them.
func ospOpen(t *testing.T, d wiring, dir string) *definitions.Service {
	t.Helper()
	st, err := openModelState(dir, true, d.deps)
	if err != nil {
		t.Fatal(err)
	}
	return st.svc
}

// ospHeadProposal reads the head of a folder and the proposal that made it.
func ospHeadProposal(t *testing.T, svc *definitions.Service) (definitions.Set, definitions.Proposal, definitions.Branch) {
	t.Helper()
	ctx := context.Background()
	head, ok, err := svc.Head(ctx)
	if err != nil || !ok || head.ProposalID == "" {
		t.Fatalf("the head has no proposal: %v %v %+v", ok, err, head)
	}
	p, err := svc.Proposal(ctx, head.ProposalID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Branch(ctx, p.BranchID)
	if err != nil {
		t.Fatal(err)
	}
	return head, p, b
}

// [REQ-786]
// model apply makes its set by a proposal it opens, approves alone and merges: the output and the JSON name the
// proposal, the set keeps the proposal, the message and the baseline of this build, and the approval says solo.
func TestOspModelApplyMakesTheSetByASoloApprovedProposal(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	file := writeModelFile(t, orgModel)
	code, out, errOut := modelCmd(t, d, "apply", "-file", file, "-data-dir", dir, "-m", "the department and the year")
	if code != exitOK || !regexp.MustCompile(`stored D-1 \([0-9a-f]{8}\) by proposal P-\S+: 2 properties added, 0 changed`).MatchString(out) {
		t.Fatalf("the output names the proposal: %d %s%s", code, out, errOut)
	}
	svc := ospOpen(t, d, dir)
	head, p, b := ospHeadProposal(t, svc)
	std, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "by proposal "+p.ID+":") || head.Baseline != std.Hash().String() || head.Origin != definitions.OriginChange ||
		head.Message != "the department and the year" || head.CreatedBy != "cli" {
		t.Errorf("the set: %+v, the proposal %s", head, p.ID)
	}
	if p.State != definitions.ProposalMerged || p.MergedSetNo != 1 || len(p.Approvals) != 1 || !p.Approvals[0].Solo ||
		p.Approvals[0].By.ID != "cli" || p.CreatedBy.ID != "cli" || p.Title != "the department and the year" {
		t.Errorf("the proposal is merged with one solo approval of its author: %+v", p)
	}
	if b.State != definitions.BranchMerged || b.Name != "one-shot/model-apply" || b.Origin != definitions.OriginChange {
		t.Errorf("the branch: %+v", b)
	}
	// a second change, as JSON: the proposal and its state are in the answer
	more := writeModelFile(t, strings.Replace(orgModel, `"properties": [`, `"properties": [{"name": "org.contract_no", "value_type": "string"},`, 1))
	_, out, errOut = modelCmd(t, d, "apply", "-file", more, "-data-dir", dir, "--json")
	var rep struct {
		Applied  bool   `json:"applied"`
		Set      int64  `json:"set"`
		Proposal string `json:"proposal_id"`
		State    string `json:"proposal_state"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil || !rep.Applied || rep.Set != 2 || rep.State != "merged" || rep.Proposal == "" || rep.Proposal == p.ID {
		t.Fatalf("apply as JSON names a new proposal: %v %s%s", err, out, errOut)
	}
	if head, p2, _ := ospHeadProposal(t, ospOpen(t, d, dir)); p2.ID != rep.Proposal || head.Message != "praxium model apply" || p2.Title != "praxium model apply" {
		t.Errorf("without a message the proposal and the set are named after the command: %+v %+v", head, p2)
	}
}

// [REQ-786]
// ingest import makes its set by a proposal too, and now gives the baseline of this build like model apply.
func TestOspIngestImportMakesTheSetByAProposalWithTheBaseline(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	ledger := writeLedger(t, "org.management_department")
	code, out, errOut := impRun(t, d, "-data-dir", dir, "-source", ledger.source, "-mapping", ledger.mapping)
	if code != exitOK || !regexp.MustCompile(`stored D-2 \([0-9a-f]{8}\) by proposal P-\S+: source src_asset_ledger added`).MatchString(out) {
		t.Fatalf("the import names its proposal: %d %s%s", code, out, errOut)
	}
	head, p, b := ospHeadProposal(t, ospOpen(t, d, dir))
	std, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	if head.Origin != definitions.OriginImport || head.Baseline != std.Hash().String() || head.Message != "praxium ingest import" ||
		p.Origin != definitions.OriginImport || len(p.Approvals) != 1 || !p.Approvals[0].Solo || b.Name != "one-shot/ingest-import" {
		t.Errorf("the import's set and proposal: %+v %+v %+v", head, p, b)
	}
}

// ospBranchCount counts the branches of a folder in each state.
func ospBranchCount(t *testing.T, svc *definitions.Service) map[definitions.BranchState]int {
	t.Helper()
	all, err := svc.Branches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[definitions.BranchState]int{}
	for _, b := range all {
		out[b.State]++
	}
	return out
}

// [REQ-786]
// The same file twice: the second run says nothing changed and opens no branch, for model apply and for ingest import.
func TestOspTheSameFileTwiceOpensNoBranch(t *testing.T) {
	d := modelWiring(t)
	dir, file := appliedFolder(t, d)
	ledger := writeLedger(t, "org.management_department")
	if code, out, errOut := impRun(t, d, "-data-dir", dir, "-source", ledger.source, "-mapping", ledger.mapping); code != exitOK {
		t.Fatalf("import: %d %s%s", code, out, errOut)
	}
	before, err := os.ReadFile(filepath.Join(dir, definitionsfile.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if code, out, _ := modelCmd(t, d, "apply", "-file", file, "-data-dir", dir); code != exitOK || !strings.Contains(out, "nothing changed") {
		t.Errorf("model apply again: %d %s", code, out)
	}
	if code, out, _ := impRun(t, d, "-data-dir", dir, "-source", ledger.source, "-mapping", ledger.mapping); code != exitOK || !strings.Contains(out, "nothing changed") {
		t.Errorf("ingest import again: %d %s", code, out)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, definitionsfile.FileName)); !bytes.Equal(after, before) {
		t.Errorf("a run that changes nothing writes nothing")
	}
	if n := ospBranchCount(t, ospOpen(t, d, dir)); n[definitions.BranchMerged] != 2 || n[definitions.BranchOpen] != 0 || n[definitions.BranchClosed] != 0 {
		t.Errorf("two merged branches and no other: %v", n)
	}
}

// [REQ-787]
// A property deprecated while a stored mapping still reads it: the check of the merged set (every mapping compiles)
// refuses the apply with the mapping and the place, and nothing is written, not even a branch.
func TestOspDeprecatingAPropertyAStoredMappingUsesIsRefusedByTheCompile(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	ledger := writeLedger(t, "org.management_department")
	if code, out, errOut := impRun(t, d, "-data-dir", dir, "-source", ledger.source, "-mapping", ledger.mapping); code != exitOK {
		t.Fatalf("import: %d %s%s", code, out, errOut)
	}
	before, err := os.ReadFile(filepath.Join(dir, definitionsfile.FileName))
	if err != nil {
		t.Fatal(err)
	}
	retired := writeModelFile(t, strings.Replace(orgModel, `"value_type": "integer"}`, `"value_type": "integer", "status": "deprecated"}`, 1))
	if code, out, _ := modelCmd(t, d, "check", "-file", retired, "-data-dir", dir); code != exitOK {
		t.Fatalf("deprecating is a compatible change of the model alone: %d %s", code, out)
	}
	code, out, errOut := modelCmd(t, d, "apply", "-file", retired, "-data-dir", dir)
	if code != exitFailure || !strings.Contains(errOut, "do not compile with these organization properties") ||
		!strings.Contains(errOut, "mapping src_asset_ledger at /feeds/0/attributes/5/attribute") || !strings.Contains(errOut, "org.introduced_year is deprecated") {
		t.Fatalf("the stored mapping stops the deprecation: %d %s%s", code, out, errOut)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, definitionsfile.FileName)); !bytes.Equal(after, before) {
		t.Errorf("a refused apply writes nothing")
	}
	if n := ospBranchCount(t, ospOpen(t, d, dir)); n[definitions.BranchOpen]+n[definitions.BranchClosed] != 0 {
		t.Errorf("a refused apply opens no branch: %v", n)
	}
}

// [REQ-786]
// -solo-approval=false leaves the proposal in review and ends with exit code 1, for both commands; the set is not
// made, the branch is open under a name the sweep does not take, and the flag takes only a truth value.
func TestOspWithoutSoloApprovalTheProposalWaitsInReview(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	file := writeModelFile(t, orgModel)
	code, out, errOut := modelCmd(t, d, "apply", "-file", file, "-data-dir", dir, "-solo-approval=false", "--json")
	var rep struct {
		Applied  bool   `json:"applied"`
		Set      int64  `json:"set"`
		Proposal string `json:"proposal_id"`
		State    string `json:"proposal_state"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil || code != exitFailure || rep.Applied || rep.Set != 0 || rep.State != "in_review" ||
		!strings.Contains(errOut, "waits in review") || !strings.Contains(errOut, "no command to approve and merge yet") {
		t.Fatalf("the proposal waits in review: %d %v %s%s", code, err, out, errOut)
	}
	svc := ospOpen(t, d, dir)
	if _, ok, err := svc.Head(context.Background()); ok || err != nil {
		t.Errorf("no set is made")
	}
	p, err := svc.Proposal(context.Background(), rep.Proposal)
	if err != nil || p.State != definitions.ProposalInReview || len(p.Approvals) != 0 {
		t.Fatalf("the proposal: %v %+v", err, p)
	}
	if b, err := svc.Branch(context.Background(), p.BranchID); err != nil || b.State != definitions.BranchOpen || b.Name != "review/model-apply" {
		t.Errorf("the branch waits open: %v %+v", err, b)
	}
	if code, out, errOut = modelCmd(t, d, "apply", "-file", file, "-data-dir", dir); code != exitOK || !strings.Contains(out, "open branches: 1") || !strings.Contains(out, "stored D-1") {
		t.Errorf("a solo apply later leaves the one in review and counts it: %d %s%s", code, out, errOut)
	}
	ledger := writeLedger(t, "org.management_department")
	code, out, errOut = impRun(t, d, "-data-dir", dir, "-source", ledger.source, "-mapping", ledger.mapping, "-solo-approval=false")
	if code != exitFailure || !strings.Contains(errOut, "waits in review") || !strings.Contains(errOut, "run praxium ingest import again without -solo-approval=false") {
		t.Errorf("ingest import: %d %s%s", code, out, errOut)
	}
	if code, _, errOut = modelCmd(t, d, "apply", "-file", file, "-data-dir", dir, "-solo-approval=maybe"); code != exitUsage {
		t.Errorf("the flag takes a truth value: %d %s", code, errOut)
	}
	var help bytes.Buffer
	if execute([]string{"model", "apply", "--help"}, &help, &help, d); !strings.Contains(help.String(), "-solo-approval") || !strings.Contains(help.String(), "by proposal") {
		t.Errorf("the help names the flag and the proposal: %s", help.String())
	}
}

// ospProductSources are the Go files of this command that are not tests.
func ospProductSources(t *testing.T) map[string]string {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = string(text)
	}
	return out
}

// [REQ-786]
// No product code of the command line applies changes to the definitions directly: the one-shot proposal is the only
// way a set is made, and it merges with the check of the whole set.
func TestOspNoProductCodeAppliesDirectly(t *testing.T) {
	sources := ospProductSources(t)
	if len(sources) < 20 {
		t.Fatalf("the sources of the command were not found: %d", len(sources))
	}
	for name, text := range sources {
		for _, banned := range []string{"definitions.ApplyInput", ".Apply(context", "svc.Apply("} {
			if strings.Contains(text, banned) {
				t.Errorf("%s calls the direct apply (%s)", name, banned)
			}
		}
	}
	if !strings.Contains(sources["defpropose.go"], "Check: o.check.mergeCheck()") || !strings.Contains(sources["defpropose.go"], "Baseline: st.std.Hash().String()") {
		t.Errorf("the merge of the one-shot proposal takes the check and the baseline of this build")
	}
}
