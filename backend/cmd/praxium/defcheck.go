package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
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
		return sampleTestProblems(plans, itemOf)
	}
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
		out = append(out, definitions.Problem{Code: e.Code, Message: e.Line()})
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
