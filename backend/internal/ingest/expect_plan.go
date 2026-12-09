package ingest

import (
	"slices"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// What the compilation checks of the expectations (REQ-170): the definition of a source cannot know the model, nor the other datasets of the mapping's source
// as the mapping reads them, so the value types and the references of the expectations of the datasets are checked here, and the expectations of the feeds
// as a whole (their columns are the columns of the view of the feed).

var ecMapExpect = reg("mapping.expectation.argument", kernel.CodeInvalidValue, "mapping", "An expectation of a feed, or its value type or its reference, is not one the model and the source have.", "owner,field,wanted,given")

// compileExpectations checks the expectations of the datasets and of the feeds against the model and the datasets of the source.
func (p *Plan) compileExpectations() {
	for _, ds := range p.Source.Datasets {
		for j, e := range ds.Expectations {
			p.checkExpectTargets(ds.ID, ptr("datasets", ds.ID, "expectations", j), e)
		}
	}
	for i, f := range p.Mapping.Feeds {
		if len(f.Expectations) == 0 {
			continue
		}
		cols, ok := p.columns[f.Dataset]
		if !ok {
			continue // the check of the feed tells a dataset that is not there
		}
		declared := map[string]bool{}
		for _, c := range cols {
			declared[c] = true
		}
		at := ptr("feeds", i, "expectations")
		CheckExpectations(f.Expectations, declared, true, func(j int, field, wanted, given string) {
			p.errs.add(ecMapExpect, at+ptr(j, field), Params{"owner": f.ID, "field": field, "wanted": wanted, "given": clip(given, idClipAt)}, "feed %s: expectation %d: %s is %s", f.ID, j, field, wanted)
		})
		for j, e := range f.Expectations {
			p.checkExpectTargets(f.ID, at+ptr(j), e)
		}
	}
}

// checkExpectTargets checks what an expectation names that is not in its own definition: the value type of the model, and the dataset and the column of a reference.
func (p *Plan) checkExpectTargets(owner, at string, e Expectation) {
	tell := func(field, wanted, given string) {
		p.errs.add(ecMapExpect, at+ptr(field), Params{"owner": owner, "field": field, "wanted": wanted, "given": clip(given, idClipAt)}, "%s: an expectation: %s is %s", owner, field, wanted)
	}
	if e.Kind == ExpectValueType && e.ValueType != "" && !slices.ContainsFunc(p.reg.ValueTypes(), func(vt model.ValueType) bool { return vt.Name == e.ValueType }) {
		tell("value_type", "the name of a value type of the model", e.ValueType)
	}
	if e.Kind != ExpectReferences || e.References == nil || e.References.Dataset == "" {
		return
	}
	i := slices.IndexFunc(p.Source.Datasets, func(d Dataset) bool { return d.ID == e.References.Dataset })
	switch {
	case i < 0 || p.Source.Datasets[i].Helper():
		tell("references", "a dataset of the source that is read for its own rows", e.References.Dataset)
	case p.Source.Datasets[i].Derived():
		tell("references", "a dataset the source gives, not one that is made", e.References.Dataset)
	case !slices.ContainsFunc(p.Source.Datasets[i].Columns, func(c Column) bool { return c.Name == e.References.Column }):
		tell("references", "a column that dataset declares", e.References.Column)
	}
}
