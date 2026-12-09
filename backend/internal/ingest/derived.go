package ingest

import (
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// Derived datasets (REQ-115, ADR-0196). An operation that changes the number of rows (expand_rows, pivot, dedupe) or reads a second input
// (join, union) is not a function of one row, so it cannot run row by row in the receiving step and cannot be run again for one record by
// the computation. A refinement that begins with one is therefore compiled into a derived dataset: a dataset of the plan like the datasets of the
// source, whose rows the receiving makes from the whole of its inputs (derivedrun.go) and which the rest of the flow (the comparison with
// the raw records, the identification, the computation, the cleaning) reads like any other. The operations that follow it in the refinement
// stay a refinement over the derived dataset, so that a feed reads the refinement by the same id as before.

// RowOps are the operations that make a derived dataset.
var RowOps = []string{OpExpandRows, OpPivot, OpJoin, OpUnion, OpDedupe}

// IsRowOp tells whether an operation makes a derived dataset.
func IsRowOp(op string) bool { return slices.Contains(RowOps, op) }

// DatasetKindDerived is the kind of a dataset a plan made of a refinement; the source never has one.
const DatasetKindDerived = "derived"

// derivedInput is one input of a derived dataset: the dataset or refinement it reads, the dataset that gives its rows, and its columns.
type derivedInput struct {
	id   string
	root string
	cols []string
}

// derivedSpec is the make of a derived dataset: the operation, its inputs in order (the first is the input of the refinement) and the columns it gives.
type derivedSpec struct {
	id     string
	ref    string
	op     Op
	inputs []derivedInput
	out    []string
	// pair is set for a dataset a link condition made (lkcond.go); op is empty then.
	pair *pairSpec
}

// Derived tells whether the dataset is one the plan made of a refinement or of a link condition: the receiving makes its rows from the rows of
// other datasets and an adapter is not asked for them.
func (d Dataset) Derived() bool { return d.Kind == DatasetKindDerived }

// DerivedInputs are the datasets (ids) a derived dataset is made of, by the datasets that give their rows; empty for a dataset that is not derived.
func (p *Plan) DerivedInputs(dataset string) []string {
	spec := p.derived[dataset]
	if spec == nil {
		return nil
	}
	var out []string
	for _, in := range spec.inputs {
		if !slices.Contains(out, in.root) {
			out = append(out, in.root)
		}
	}
	return out
}

// derivedSuffix ends the id of the dataset a refinement made.
const derivedSuffix = "-d"

// derivedID is the id of the derived dataset of a refinement.
func derivedID(ref string) string { return suffixed(ref, derivedSuffix) }

// suffixed is an id made of another with a suffix, cut so that it is no longer than an id may be.
func suffixed(ref, suffix string) string {
	if len(ref)+len(suffix) > IDMaxLength {
		ref = ref[:IDMaxLength-len(suffix)]
	}
	return ref + suffix
}

// compileRowOp checks the first operation of a refinement that is one of RowOps and, when it is whole, makes its derived dataset. It gives the
// columns the dataset has (what the operations after it read), and false when the operation is wrong (every mistake in it is told).
func (p *Plan) compileRowOp(r Refinement, ri int, cols []string) ([]string, bool) {
	op := r.Ops[0]
	o := opCheck{c: p.errs, ref: r, n: 1, at: ptr("refinements", ri, "ops", 0)}
	before := p.errs.count()
	o.unusedFields(op)
	spec := &derivedSpec{id: derivedID(r.ID), ref: r.ID, op: op, inputs: []derivedInput{p.inputOf(r.Input, cols)}}
	var out []string
	switch op.Op {
	case OpExpandRows:
		out = o.checkExpand(op, cols)
	case OpPivot:
		out = o.checkPivot(op, cols)
	case OpJoin:
		out = o.checkJoin(p, spec, cols)
	case OpUnion:
		out = o.checkUnion(p, spec, cols)
	case OpDedupe:
		out = o.checkDedupe(op, cols)
	}
	for _, in := range spec.inputs {
		o.checkInputRead(p, in)
	}
	if p.errs.count() > before {
		return out, false
	}
	if p.columns[spec.id] != nil || p.derived[spec.id] != nil {
		o.arg("op", "the dataset %q this refinement makes has the id of another dataset or refinement", spec.id)
		return out, false
	}
	spec.out = out
	p.addDerived(spec, derivedSens(p, spec))
	return out, true
}

func (p *Plan) inputOf(id string, cols []string) derivedInput {
	return derivedInput{id: id, root: p.roots[id], cols: cols}
}

// addDerived makes the dataset of a spec and puts it into the plan: its columns and its sensitivity, and its place at the end of the datasets of the source (the
// inputs of a derived dataset are all before it, so it is received after them).
func (p *Plan) addDerived(spec *derivedSpec, sens colSens) {
	ds := Dataset{ID: spec.id, Name: "derived by " + spec.ref, Kind: DatasetKindDerived, Deletion: DeletionAbsentInFull}
	for _, c := range spec.out {
		col := Column{Name: c}
		if s := sens.of(c); s != model.SensitivityOpen {
			col.Sensitivity = string(s)
		}
		ds.Columns = append(ds.Columns, col)
	}
	if p.derived == nil {
		p.derived = map[string]*derivedSpec{}
	}
	p.derived[spec.id] = spec
	p.ownDatasets()
	p.Source.Datasets = append(p.Source.Datasets, ds)
	p.columns[spec.id], p.roots[spec.id], p.sens[spec.id] = spec.out, spec.id, sens
}

// ownDatasets makes the datasets of the plan a slice of its own, so that adding a derived dataset never writes into the slice of the source the plan was compiled from.
func (p *Plan) ownDatasets() {
	if !p.ownsDatasets {
		p.Source.Datasets = slices.Clone(p.Source.Datasets)
		p.ownsDatasets = true
	}
}

// checkInputRead refuses an input read after a cursor: a derived dataset is made of whole inputs, and a read that gives only what changed would leave out the
// rows a join or a pivot needs of the others.
func (o opCheck) checkInputRead(p *Plan, in derivedInput) {
	for _, d := range p.Source.Datasets {
		if d.ID == in.root && d.IsIncremental() {
			o.arg("op", "%s reads %q, which comes from dataset %s that is read after a cursor (receive_mode incremental); a derived dataset is made of whole inputs", o.op(), in.id, d.ID)
		}
	}
}

// checkExpand checks expand_rows: the column to cut, the separator, and the column the values go into (none: the cell is replaced by the value).
func (o opCheck) checkExpand(op Op, cols []string) []string {
	o.inputColumn("column", op.Column, cols)
	if op.Separator == "" {
		o.arg("separator", "expand_rows needs the separator the cell is cut at")
	}
	if len(op.Into) > 1 {
		o.arg("into", "expand_rows makes at most one column")
	}
	return o.newColumns(cols, op.Into)
}

// checkPivot checks pivot: the columns that tell which rows are one, the column whose values become columns, the column they take their value from, and the list of the values.
func (o opCheck) checkPivot(op Op, cols []string) []string {
	if len(op.GroupBy) == 0 {
		o.arg("group_by", "pivot needs the columns that make rows one row")
	}
	for _, c := range op.GroupBy {
		o.inputColumn("group_by", c, cols)
	}
	o.inputColumn("pivot_column", op.PivotColumn, cols)
	o.inputColumn("value_column", op.ValueColumn, cols)
	if len(op.PivotValues) == 0 {
		o.arg("pivot_values", "pivot needs the values of pivot_column that become columns: columns are never made of the values that come")
	}
	names := op.Into
	if len(names) == 0 {
		names = op.PivotValues
	} else if len(names) != len(op.PivotValues) {
		o.arg("into", "into names %d columns and pivot_values lists %d values: one column for each value, in order", len(op.Into), len(op.PivotValues))
	}
	seen := map[string]bool{}
	for _, v := range op.PivotValues {
		if seen[v] || strings.TrimSpace(v) == "" {
			o.arg("pivot_values", "the value %q is empty or listed twice", v)
		}
		seen[v] = true
	}
	return o.newColumns(slices.Clone(op.GroupBy), names)
}

// checkJoin checks join: the other input, the pairs of columns, the kind, and the columns taken from the other input.
func (o opCheck) checkJoin(p *Plan, spec *derivedSpec, left []string) []string {
	op := spec.op
	right, ok := p.columns[op.With]
	if !ok {
		o.add(ecMapRefInput, "with", Params{"refinement": o.ref.ID, "input": op.With, "available": p.datasetIDs()}, "join reads %q, which is no dataset or earlier refinement", op.With)
		return left
	}
	spec.inputs = append(spec.inputs, p.inputOf(op.With, right))
	if len(op.On) == 0 {
		o.arg("on", "join needs the pairs of columns to match: a column of the left input and one of the right")
	}
	for _, pair := range op.On {
		o.inputColumn("on", pair.Left, left)
		o.inputColumn("on", pair.Right, right)
	}
	if op.Kind != "" && op.Kind != JoinInner && op.Kind != JoinLeft {
		o.arg("kind", "join kind %q: it is %s or %s", op.Kind, JoinInner, JoinLeft)
	}
	for _, c := range op.Columns {
		o.inputColumn("columns", c, right)
	}
	taken := joinTaken(op, right)
	named := make([]string, len(taken))
	for i, c := range taken {
		named[i] = c
		if to, ok := op.Rename[c]; ok {
			named[i] = to
		}
	}
	for c := range op.Rename {
		if !slices.Contains(taken, c) {
			o.arg("rename", "rename names column %q, which is not one of the columns taken from the right input", c)
		}
	}
	return o.newColumns(slices.Clone(left), named)
}

// join kinds.
const (
	JoinInner = "inner"
	JoinLeft  = "left"
)

// joinTaken are the columns of the right input a join adds: the ones named in columns, or all of them.
func joinTaken(op Op, right []string) []string {
	if len(op.Columns) > 0 {
		return op.Columns
	}
	return right
}

// checkUnion checks union: the inputs are put after the first, and every one has the columns of the first.
func (o opCheck) checkUnion(p *Plan, spec *derivedSpec, first []string) []string {
	if len(spec.op.Inputs) == 0 {
		o.arg("inputs", "union needs the inputs that are put after the refinement's own input")
	}
	for _, id := range spec.op.Inputs {
		cols, ok := p.columns[id]
		if !ok {
			o.add(ecMapRefInput, "inputs", Params{"refinement": o.ref.ID, "input": id, "available": p.datasetIDs()}, "union reads %q, which is no dataset or earlier refinement", id)
			continue
		}
		spec.inputs = append(spec.inputs, p.inputOf(id, cols))
		if !sameNames(first, cols) {
			o.arg("inputs", "union puts rows of %q after rows of %q, and the columns differ: %s against %s", id, o.ref.Input, columnList(cols), columnList(first))
		}
	}
	return first
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// checkDedupe checks dedupe: the columns that tell two rows are the same, the column that says which one stays, and which end of it.
func (o opCheck) checkDedupe(op Op, cols []string) []string {
	if len(op.Columns) == 0 {
		o.arg("columns", "dedupe needs the columns that make two rows the same")
	}
	for _, c := range op.Columns {
		o.inputColumn("columns", c, cols)
	}
	if op.OrderBy != "" {
		o.inputColumn("order_by", op.OrderBy, cols)
	}
	if op.Keep != "" && op.Keep != KeepFirst && op.Keep != KeepLast {
		o.arg("keep", "dedupe keeps %s or %s, not %q", KeepFirst, KeepLast, op.Keep)
	}
	return cols
}

// What dedupe keeps of the rows that are the same.
const (
	KeepFirst = "first"
	KeepLast  = "last"
)

// derivedSens is the sensitivity of the columns of a derived dataset: a column that is carried keeps its own, a column an operation makes from a cell takes the one of its source.
func derivedSens(p *Plan, spec *derivedSpec) colSens {
	in := p.sens[spec.inputs[0].id]
	switch spec.op.Op {
	case OpPivot:
		return pivotSens(spec.op, in)
	case OpJoin:
		return joinSens(p, spec, in)
	case OpUnion:
		return unionSens(p, spec, in)
	}
	out := copySens(in)
	if spec.op.Op == OpExpandRows && len(spec.op.Into) == 1 {
		out[spec.op.Into[0]] = in.of(spec.op.Column)
	}
	return out
}

func copySens(in colSens) colSens {
	out := colSens{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

// pivotSens: a group column keeps its own, and a column made of the values takes the highest of the value column and the column that names it.
func pivotSens(op Op, in colSens) colSens {
	out := colSens{}
	for _, c := range op.GroupBy {
		out[c] = in.of(c)
	}
	names := op.Into
	if len(names) == 0 {
		names = op.PivotValues
	}
	for _, n := range names {
		out[n] = in.highest(op.ValueColumn, op.PivotColumn)
	}
	return out
}

// joinSens: the columns of the left side keep theirs and those taken from the right side take the ones they have there.
func joinSens(p *Plan, spec *derivedSpec, in colSens) colSens {
	out := copySens(in)
	right := p.sens[spec.op.With]
	for _, c := range joinTaken(spec.op, spec.inputs[1].cols) {
		to := c
		if r, ok := spec.op.Rename[c]; ok {
			to = r
		}
		out[to] = right.of(c)
	}
	return out
}

// unionSens: a column takes the highest of the sensitivities it has in the inputs.
func unionSens(p *Plan, spec *derivedSpec, in colSens) colSens {
	out := colSens{}
	for _, c := range spec.out {
		s := in.of(c)
		for _, x := range spec.inputs[1:] {
			if t := p.sens[x.id].of(c); t.Rank() > s.Rank() {
				s = t
			}
		}
		out[c] = s
	}
	return out
}
