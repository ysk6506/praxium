package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/defkinds"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// The check of a merged definition set (ADR-0142 decision 5, ADR-0143). One function judges the whole set a merge would
// make, whichever command makes it: the organization properties put together with the standard model, no breaking
// change of them against the head, every source and mapping compiled with that model, and the limits the model keeps
// (properties per target and in all). The limits of the store itself (items, bodies, branches) are kept by the store.
// The commands that write the definitions run it on the set they would make before they open a branch, and the merge
// runs it again on the set it makes, just before the write.

// setCheck judges merged sets against the definitions of one data folder.
type setCheck struct {
	st *modelState
}

// judge reads the items of a merged set and checks them, in this order: the overlays, the model they make with the
// standard one, the changes of the overlays against the head, the documents of ingestion and their compiling. It
// returns the first thing that is wrong, with every mistake of that kind in it.
func (c setCheck) judge(ctx context.Context, items []definitions.ResolvedItem) error {
	_, err := c.compiled(ctx, items)
	return err
}

// compiled is judge that gives the plans the set compiles to (none for a set without sources and mappings), for what is told of a set that
// passes: the ties of the ranks (ADR-0154).
func (c setCheck) compiled(ctx context.Context, items []definitions.ResolvedItem) ([]*ingest.Plan, error) {
	overlays, err := overlaysOfItems(items)
	if err != nil {
		return nil, err
	}
	reg, errs := c.st.composed(overlays)
	if len(errs) > 0 {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the organization properties stored in %s do not fit the model (%s); mend them with praxium model apply first",
			c.st.dir, errText(joinErrors(errs)))
	}
	if err := c.noBreaking(ctx, overlays, items); err != nil {
		return nil, err
	}
	docs, err := ingestionOf(items)
	if err != nil {
		return nil, err
	}
	if len(docs.sources)+len(docs.mappings) == 0 {
		return nil, nil
	}
	return ingest.CompileSet(reg, docs.set())
}

// noBreaking refuses overlays that change the ones of the head in a way that breaks: the head is read now, so a merge
// compares with the head it merges onto. A property gone is removed, not breaking, when no mapping of the history, nor
// one of the set the merge makes (items), ever named it (ADR-0142 decision 6, ADR-0163); the history is read only when
// a property is gone.
func (c setCheck) noBreaking(ctx context.Context, overlays []model.Overlay, items []definitions.ResolvedItem) error {
	head, ok, err := c.st.svc.Head(ctx)
	if err != nil || !ok {
		return err
	}
	stored, err := c.st.overlaysOf(ctx, head.No)
	if err != nil {
		return err
	}
	var hist *defHistory
	if anyPropertyGone(stored, overlays) {
		if hist, err = readDefHistory(ctx, c.st); err != nil {
			return err
		}
		hist = hist.withSet(items)
	}
	var broken []string
	compareOverlays(stored, overlays, hist.unusedOf, func(o, _ model.Overlay, _, _ bool, changes []model.Change) {
		for _, ch := range changes {
			if ch.Kind == model.ChangeBreaking {
				broken = append(broken, targetNameOf(c.st.base, o.Target)+": "+ch.Detail)
			}
		}
	})
	if len(broken) == 0 {
		return nil
	}
	return kernel.Errorf(kernel.CodeInvalidValue, "%d breaking change(s) of the organization properties against D-%d: %s",
		len(broken), head.No, strings.Join(broken, "; "))
}

// mergeCheck is the check as the merge of the definitions takes it: every mistake is a problem of the merged set, and so is a failed
// sample test of a mapping (REQ-171).
func (c setCheck) mergeCheck() definitions.CheckFunc {
	return func(ctx context.Context, merged []definitions.ResolvedItem) []definitions.Problem {
		plans, err := c.compiled(ctx, merged)
		if err != nil {
			return problemsOf(err)
		}
		itemOf := func(mapping string) string {
			for _, it := range merged {
				if it.Kind == ingest.ItemKindMapping && (it.Name == mapping) {
					return it.ItemID
				}
			}
			return ""
		}
		out := sampleTestProblems(plans, itemOf)
		out = append(out, c.queryItemProblems(merged)...)
		return append(out, c.monitorProblems(merged, plans)...)
	}
}

// monitorProblems judges what the objectives and the rules of the alerts of a merged set are about (ADR-0219): the feed, the object type or the attribute an
// objective is about, the resource and the objective a rule names have to be in the lineage of the set, or what it says is judged by nothing for ever (its health
// is unknown) and no one is told. The check is of the set the merge makes, so an objective may come with the mapping it is about.
func (c setCheck) monitorProblems(merged []definitions.ResolvedItem, plans []*ingest.Plan) []definitions.Problem {
	docs := monitorDocsOf(merged)
	if len(docs) == 0 {
		return nil
	}
	g, err := lineageOfItems(c.st, merged, plans)
	if err != nil {
		return problemsOf(err)
	}
	var out []definitions.Problem
	for _, d := range docs {
		what := "the objective "
		if d.Alert {
			what = "the alert rule "
		}
		for _, t := range d.Targets {
			if !g.HasNode(t) {
				kind, id, _ := strings.Cut(t, ":")
				code, pointer := "objective.target.unknown", "/target/id"
				if d.Alert {
					code, pointer = "alert_rule.match.resource_id.unknown", "/match/resource_id"
				}
				out = append(out, definitions.Problem{ItemID: d.ItemID, Code: code, Pointer: pointer, Params: map[string]any{"kind": kind, "id": id},
					Message: what + d.Name + " is about " + kind + " " + id + ", which the definitions of the set do not have: no source and mapping of the set makes it"})
			}
		}
		if d.Objective != "" {
			if id := "objective:" + d.Objective; !g.HasNode(id) {
				out = append(out, definitions.Problem{ItemID: d.ItemID, Code: "alert_rule.match.objective.unknown", Pointer: "/match/objective", Params: map[string]any{"id": d.Objective},
					Message: what + d.Name + " is about the objective " + d.Objective + ", which the definitions of the set do not have"})
			}
		}
	}
	return out
}

// queryItemProblems judges the saved queries and the edge definitions of a merged set without a database (ADR-0195): the documents are what a document of
// the kind must be, the names of the tools and of the views do not meet one another, and the name of a view is not the name of a view of the model. What
// needs the database (does the SELECT work in a KG) is not judged here: a KG that cannot use an edge definition says so, and a saved query that the database
// cannot prepare is kept as a broken one with the reason.
func (c setCheck) queryItemProblems(merged []definitions.ResolvedItem) []definitions.Problem {
	var out []definitions.Problem
	var edgeIDs []string
	tools := map[string]string{}
	for _, it := range merged {
		switch it.Kind {
		case definitions.KindSavedQuery:
			out = append(out, savedQueryProblems(it, tools)...)
		case definitions.KindObjective:
			out = append(out, objectiveProblems(it)...)
		case definitions.KindAlertRule:
			out = append(out, alertRuleProblems(it)...)
		case definitions.KindIdentityExceptions:
			out = append(out, c.exceptionsProblems(it)...)
		case definitions.KindEdgeDefinition:
			ps, ok := edgeDefinitionProblems(it)
			out = append(out, ps...)
			if ok {
				edgeIDs = append(edgeIDs, it.Name)
			}
		}
	}
	if len(edgeIDs) > 0 {
		out = append(out, c.edgeNameProblems(merged, edgeIDs)...)
	}
	return out
}

// itemProblems judges the document of one saved query, edge definition, objective or alert rule (defkinds.CheckItem): each problem is at the
// pointer of its field with a code of its own and the values of its sentence (REQ-1272), and its sentence names the item as it always did.
func itemProblems(it definitions.ResolvedItem) ([]definitions.Problem, bool) {
	ps, _ := defkinds.CheckItem(it.Kind, it.Name, it.Body)
	words := strings.ReplaceAll(it.Kind, "_", " ")
	out := make([]definitions.Problem, 0, len(ps))
	for _, p := range ps {
		out = append(out, definitions.Problem{ItemID: it.ItemID, Pointer: p.Pointer, Code: p.Code, Params: p.Params, Message: "the " + words + " " + it.Name + p.Pointer + ": " + p.Message})
	}
	for _, p := range ps {
		if strings.HasSuffix(p.Code, ".body.invalid") || strings.HasSuffix(p.Code, ".field.type") || strings.HasSuffix(p.Code, ".field.unknown") {
			return out, false
		}
	}
	return out, true
}

// savedQueryProblems judges one saved query; tools holds the names of the tools of the ones before it.
func savedQueryProblems(it definitions.ResolvedItem, tools map[string]string) []definitions.Problem {
	out, _ := itemProblems(it)
	if other, ok := tools[savedquery.ToolName(it.Name)]; ok {
		out = append(out, definitions.Problem{ItemID: it.ItemID, Pointer: "/id", Code: savedquery.CodeToolName, Params: map[string]any{"other": other},
			Message: "the saved queries " + other + " and " + it.Name + " make the same name of a tool"})
	}
	tools[savedquery.ToolName(it.Name)] = it.Name
	return out
}

// edgeDefinitionProblems judges one edge definition; ok is false when its body is no document at all.
func edgeDefinitionProblems(it definitions.ResolvedItem) (out []definitions.Problem, ok bool) {
	return itemProblems(it)
}

// edgeNameProblems finds the edge definitions whose view would take the name of a view of the model.
func (c setCheck) edgeNameProblems(merged []definitions.ResolvedItem, edgeIDs []string) []definitions.Problem {
	overlays, err := overlaysOfItems(merged)
	if err != nil {
		return nil
	}
	reg, errs := c.st.composed(overlays)
	if len(errs) != 0 {
		return nil
	}
	if err := pgschema.CheckEdgeViewNames(reg, edgeIDs); err != nil {
		return []definitions.Problem{{Code: savedquery.CodeEdgeExists, Params: map[string]any{}, Message: errText(err)}}
	}
	return nil
}

// problemsOf turns what judge returned into the problems of a merge: one for each mistake of the documents of
// ingestion, else one for the error.
func problemsOf(err error) []definitions.Problem {
	if err == nil {
		return nil
	}
	se, ok := ingest.SetErrorsOf(err)
	if !ok {
		return []definitions.Problem{{Code: string(kernel.CodeOf(err)), Message: errText(err)}}
	}
	out := make([]definitions.Problem, 0, len(se.List)+1)
	for _, e := range se.List {
		out = append(out, definitions.Problem{Pointer: e.Pointer, Code: e.Code, Params: setErrorParams(e), Message: e.Line()})
	}
	if se.Omitted > 0 {
		out = append(out, definitions.Problem{Code: string(kernel.CodeInvalidValue), Message: fmt.Sprintf("and %d more", se.Omitted)})
	}
	return out
}

// setErrorsInOne makes one error of the mistakes of the documents of ingestion, every one of them in the text, for a
// command that prints one line; any other error is given back as it is.
func setErrorsInOne(err error) error {
	se, ok := ingest.SetErrorsOf(err)
	if !ok {
		return err
	}
	lines := make([]string, 0, len(se.List))
	for _, e := range se.List {
		lines = append(lines, e.Line())
	}
	return kernel.Errorf(kernel.CodeInvalidValue, "the stored sources and mappings do not compile with these organization properties (%d problems): %s",
		len(se.List)+se.Omitted, strings.Join(lines, "; "))
}

// setErrorParams are the values the sentence of an error of a document of a set is made of, with the name of the document.
func setErrorParams(e ingest.SetError) map[string]any {
	params := map[string]any{"document": e.Document, "name": e.Name}
	for k, v := range e.Params {
		params[k] = v
	}
	return params
}

// objectiveProblems judges one objective (ADR-0203): the document is what a document of an objective must be, and its id is the name of the item.
func objectiveProblems(it definitions.ResolvedItem) []definitions.Problem {
	ps, _ := itemProblems(it)
	return ps
}

// alertRuleProblems judges one rule of the alerts (ADR-0216): the document is what a document of a rule must be, and its id is the name of the item.
func alertRuleProblems(it definitions.ResolvedItem) []definitions.Problem {
	ps, _ := itemProblems(it)
	return ps
}

// exceptionsProblems judges the item of the exceptions of identity of a merged set (ADR-0242 decision 3): the document is what a document of the kind must be, its type
// is the name of the item, and the type is an object type of the model.
func (c setCheck) exceptionsProblems(it definitions.ResolvedItem) []definitions.Problem {
	out, ok := itemProblems(it)
	if !ok || c.st == nil || c.st.std == nil {
		return out
	}
	if _, known := c.st.std.ObjectTypeByName(it.Name); !known {
		out = append(out, definitions.Problem{ItemID: it.ItemID, Pointer: "/type", Code: duplicates.CodeTypeUnknown, Params: map[string]any{"type": it.Name},
			Message: "the exceptions of identity are of the type " + it.Name + ", which the model does not have"})
	}
	return out
}
