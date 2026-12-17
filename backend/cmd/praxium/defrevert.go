package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The revert of the definitions (ADR-0142 decision 19, ADR-0163): the restore of the store, with the organization
// properties adjusted (model.RestoreOverlay) and the sources and mappings exactly as D-N has them, merged by the frame of
// a one-shot proposal with the origin restore. A new set is made; no set is rewound or deleted.

// revertNote is what the adjustment did with one organization property.
type revertNote struct {
	Target   string `json:"target"`
	Property string `json:"property"`
	Name     string `json:"name"`
	What     string `json:"what"`
	Detail   string `json:"detail"`
}

// revertItem is one item the revert changes.
type revertItem struct {
	Op   string `json:"op"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// revertReport is what "definitions revert" says.
type revertReport struct {
	DryRun        bool         `json:"dry_run"`
	Reverted      bool         `json:"reverted"`
	To            int64        `json:"to"`
	Scope         string       `json:"scope"`
	Head          int64        `json:"head"`
	Set           int64        `json:"set"`
	Hash          string       `json:"hash"`
	Proposal      string       `json:"proposal_id,omitempty"`
	ProposalState string       `json:"proposal_state,omitempty"`
	Items         []revertItem `json:"items"`
	Properties    []revertNote `json:"properties"`
	Refused       string       `json:"refused,omitempty"`
	Message       string       `json:"message"`
	Notes         []string     `json:"notes,omitempty"`
}

// revertPlan is what a revert would do, worked out without writing.
type revertPlan struct {
	report  revertReport
	entries []definitions.BranchEntry
	adjust  definitions.AdjustFunc
	refused error
}

// definitionsRevert is `praxium definitions revert`.
func definitionsRevert(f definitionsFlags, out io.Writer, w wiring) error {
	ctx := context.Background()
	if f.dryRun {
		st, err := openModelState(f.dataDir, true, w.deps)
		if err != nil {
			return err
		}
		plan, err := planRevert(ctx, st, f)
		if err != nil {
			return err
		}
		plan.report.Message = dryRunMessage(plan)
		return errors.Join(printRevert(out, f.asJSON, plan.report), plan.refused)
	}
	disk, err := openDefinitionsDisk(f.dataDir, false)
	if err != nil {
		return err
	}
	fix := fmt.Sprintf("Ask the server instead (POST /v1/definition-sets/%d/restores with a token that may edit the definitions, no -data-dir): the revert goes to it as a proposal.", f.setNo)
	hold, err := lockForDirectWrite(disk, w, out, directWriteOf{"definitions revert", fix, f.asJSON, func(err error) error { return applyLocked(f.dataDir, err) }})
	if err != nil {
		return err
	}
	defer hold.release()
	st, err := openModelState(f.dataDir, false, w.deps)
	if err != nil {
		return err
	}
	plan, err := planRevert(ctx, st, f)
	if err != nil {
		return err
	}
	if err := writeRevert(ctx, f, out, st, plan, w); err != nil {
		return err
	}
	if !f.asJSON && !f.dryRun && len(plan.entries) > 0 { // it says it wrote the folder only when it wrote something
		fmt.Fprintln(out, directWriteNote)
	}
	return nil
}

func dryRunMessage(plan *revertPlan) string {
	switch {
	case len(plan.entries) == 0:
		return fmt.Sprintf("nothing to change: the head D-%d already holds what D-%d holds after the adjustment", plan.report.Head, plan.report.To)
	case plan.refused != nil:
		return "dry run: nothing was stored, and the revert would be refused: " + errText(plan.refused)
	}
	return fmt.Sprintf("dry run: nothing was stored; the revert would make D-%d", plan.report.Head+1)
}

// planRevert works out the changes of the restore of D-N onto the head, with the adjustment, and judges the set they
// would make with the check of a merge.
func planRevert(ctx context.Context, st *modelState, f definitionsFlags) (*revertPlan, error) {
	if !st.hasHead {
		return nil, kernel.Errorf(kernel.CodeNotFound, "no definitions are stored in %s: there is no set to revert to", st.dir)
	}
	if _, err := st.svc.Set(ctx, f.setNo); err != nil {
		return nil, kernel.Wrap(kernel.CodeNotFound, err, fmt.Sprintf("no definition set D-%d (praxium definitions history lists them)", f.setNo))
	}
	hist, err := readDefHistory(ctx, st)
	if err != nil {
		return nil, err
	}
	plan := &revertPlan{report: revertReport{DryRun: f.dryRun, To: f.setNo, Scope: f.scope, Head: st.head.No, Set: st.head.No, Hash: st.head.Hash,
		Items: []revertItem{}, Properties: []revertNote{}}}
	collect := func(n revertNote) { plan.report.Properties = append(plan.report.Properties, n) }
	if plan.entries, err = st.svc.RestoreEntries(ctx, definitions.RestoreInput{SetNo: f.setNo, Adjust: revertAdjust(st, hist, f.scope, collect)}); err != nil {
		return nil, err
	}
	plan.adjust = revertAdjust(st, hist, f.scope, nil)
	if len(plan.entries) == 0 {
		return plan, nil
	}
	items, err := st.svc.SetItems(ctx, st.head.No)
	if err != nil {
		return nil, err
	}
	plan.report.Items = revertItems(items, plan.entries)
	laid, _, err := layOn(items, entryChanges(plan.entries))
	if err != nil {
		return nil, err
	}
	if err := (setCheck{st: st}).judge(ctx, laid); err != nil {
		plan.refused = revertRefusal(err, f.scope)
		plan.report.Refused = errText(plan.refused)
	}
	return plan, nil
}

// revertAdjust is the adjustment of the restore: an overlay goes through model.RestoreOverlay with the judgement of
// the history; a source or a mapping is D-N's (scope all) or stays as the head has it (scope org). collect, when given,
// gets a note for every property that does not simply go back.
func revertAdjust(st *modelState, hist *defHistory, scope string, collect func(revertNote)) definitions.AdjustFunc {
	return func(itemID, kind string, target, head *definitions.ResolvedItem) (json.RawMessage, bool, error) {
		if kind != model.OverlayKind {
			switch {
			case scope == revertScopeAll:
				return nil, false, nil
			case head == nil:
				return nil, true, nil
			}
			return head.Body, false, nil
		}
		want, wantErr := overlayOfItem(target)
		cur, curErr := overlayOfItem(head)
		if err := errors.Join(wantErr, curErr); err != nil {
			return nil, false, err
		}
		of := want
		if of == nil {
			of = cur
		}
		unused := hist.unusedOf(itemID, of.Target)
		o, holds, notes := model.RestoreOverlay(want, cur, func(p model.Property) bool { return !unused(p) })
		for _, n := range notes {
			if collect != nil {
				collect(revertNote{Target: targetNameOf(st.base, of.Target), Property: n.Property.String(), Name: n.Name, What: n.What, Detail: n.Detail})
			}
		}
		if !holds {
			return nil, true, nil
		}
		body, err := o.Body()
		return body, false, err
	}
}

// overlayOfItem reads the overlay of an item; nil for no item.
func overlayOfItem(it *definitions.ResolvedItem) (*model.Overlay, error) {
	if it == nil {
		return nil, nil
	}
	o, err := model.ParseOverlay(it.Body)
	if err != nil {
		return nil, kernel.Wrap(kernel.CodeInvalidValue, err, "the item "+it.ItemID+" of the definitions")
	}
	return &o, nil
}

// entryChanges are the entries of a branch as the changes layOn lays on the items of the head.
func entryChanges(entries []definitions.BranchEntry) []definitions.Change {
	out := make([]definitions.Change, len(entries))
	for i, e := range entries {
		out[i] = definitions.Change{ItemID: e.ItemID, Kind: e.Kind, Name: e.Name, SchemaVersion: e.SchemaVersion, Body: e.Body, Remove: e.Op == definitions.OpRemove}
	}
	return out
}

// revertItems names the items the entries change; a removed item is named as the head has it.
func revertItems(head []definitions.ResolvedItem, entries []definitions.BranchEntry) []revertItem {
	byID := map[string]definitions.ResolvedItem{}
	for _, it := range head {
		byID[it.ItemID] = it
	}
	out := make([]revertItem, 0, len(entries))
	for _, e := range entries {
		kind, name := e.Kind, e.Name
		if e.Op == definitions.OpRemove {
			kind, name = byID[e.ItemID].Kind, byID[e.ItemID].Name
		}
		out = append(out, revertItem{Op: string(e.Op), Kind: kind, Name: name})
	}
	return out
}

// revertRefusal says why the set a revert would make fails its check. A mapping that uses a deprecated property is
// the case a revert makes itself, and the message names the properties and the way out (ADR-0142 decision 19: the
// revert does not widen by itself).
func revertRefusal(err error, scope string) error {
	se, ok := ingest.SetErrorsOf(err)
	if !ok {
		return err
	}
	var lines []string
	for _, e := range se.List {
		if e.Code == "mapping.attribute.deprecated" {
			lines = append(lines, e.Line())
		}
	}
	if len(lines) == 0 {
		return setErrorsInOne(err)
	}
	if scope == revertScopeOrg {
		return kernel.Errorf(kernel.CodeInvalidValue, "the mappings of the head, which -scope org keeps, use organization properties the revert leaves deprecated (%s); "+
			"revert with -scope all to bring the mappings back too, or change the mappings first with praxium ingest import", strings.Join(lines, "; "))
	}
	return kernel.Errorf(kernel.CodeInvalidValue, "a mapping the revert brings back uses an organization property that the head deprecated and the revert leaves deprecated (%s); "+
		"the property has to come back too: give it the status active with praxium model apply, then revert again", strings.Join(lines, "; "))
}

// writeRevert opens the branch of the restore and takes it through the review, the approval and the merge, as a
// one-shot proposal does. A step that fails closes the branch and the proposal with the reason.
func writeRevert(ctx context.Context, f definitionsFlags, out io.Writer, st *modelState, plan *revertPlan, w wiring) error {
	rep := plan.report
	if len(plan.entries) == 0 {
		rep.Message = dryRunMessage(plan)
		return printRevert(out, f.asJSON, rep)
	}
	if plan.refused != nil {
		rep.Message = "nothing was stored: " + errText(plan.refused)
		return errors.Join(printRevert(out, f.asJSON, rep), kernel.Wrap(kernel.CodeOf(plan.refused), plan.refused, "the revert is refused"))
	}
	o := oneShot{command: "definitions revert", origin: definitions.OriginRestore, actor: definitions.Actor{ID: applyActor(w)}, message: f.message,
		review: f.review, check: setCheck{st: st}}
	title := o.title()
	if strings.TrimSpace(f.message) == "" {
		title = fmt.Sprintf("praxium definitions revert -to D-%d", f.setNo)
	}
	notes, err := sweepBranches(ctx, st.svc, w.clock, o)
	if err != nil {
		return err
	}
	_, p, err := st.svc.Restore(ctx, definitions.RestoreInput{SetNo: f.setNo, Title: title, Summary: f.message, Actor: o.actor,
		Name: o.branchName(), Adjust: plan.adjust})
	if err != nil {
		return err
	}
	res, err := reviewAndMerge(ctx, st, o, p)
	rep.Notes, rep.Proposal, rep.ProposalState = notes, res.proposal.ID, string(res.proposal.State)
	if err != nil {
		return closeAfter(ctx, st.svc, p.ID, o.actor, err)
	}
	if res.inReview {
		rep.Message = fmt.Sprintf("the proposal %s waits in review; nothing was merged", res.proposal.ID)
		return errors.Join(printRevert(out, f.asJSON, rep), inReviewError(o.command, res.proposal.ID))
	}
	rep.Reverted, rep.Set, rep.Hash = res.changed, res.set.No, res.set.Hash
	rep.Message = fmt.Sprintf("stored D-%d (%s) by proposal %s: the content of D-%d", res.set.No, short(res.set.Hash), res.proposal.ID, f.setNo)
	if len(rep.Properties) > 0 {
		rep.Message += ", with the organization properties adjusted as listed"
	}
	return printRevert(out, f.asJSON, rep)
}

func printRevert(out io.Writer, asJSON bool, r revertReport) error {
	if asJSON {
		return printJSON(out, r)
	}
	for _, n := range r.Notes {
		fmt.Fprintln(out, n)
	}
	fmt.Fprintf(out, "revert to D-%d (scope %s, head D-%d): %d item(s) change\n", r.To, r.Scope, r.Head, len(r.Items))
	for _, it := range r.Items {
		fmt.Fprintf(out, "  %-7s %-13s %s\n", it.Op, it.Kind, it.Name)
	}
	if len(r.Properties) > 0 {
		fmt.Fprintln(out, "organization properties")
		for _, n := range r.Properties {
			fmt.Fprintf(out, "  %-11s %s %s: %s\n", n.What, n.Target, n.Name, n.Detail)
		}
	}
	fmt.Fprintln(out, r.Message)
	if r.Reverted {
		fmt.Fprintln(out, "A running praxium reads the definitions when it starts: start praxium local or api serve again for the change to show.")
	}
	return nil
}
