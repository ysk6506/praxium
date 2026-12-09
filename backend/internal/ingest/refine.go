package ingest

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// opCheck is one operation of a refinement being checked: where it is, for the errors it gives.
type opCheck struct {
	c   *collector
	ref Refinement
	n   int
	at  string
}

// add records an error of the operation. The sentence has always been the one of the operation's own error inside the
// sentence of the refinement, so it carries the kernel code word of the inner one ("invalid_value: ...").
func (o opCheck) add(ec *errCode, field string, params Params, format string, args ...any) {
	params["refinement"], params["operation"] = o.ref.ID, o.n
	inner := fmt.Sprintf(format, args...)
	o.c.add(ec, o.at+ptr(field), params, "refinement %s, operation %d: %s: %s", o.ref.ID, o.n, o.kind(ec), inner)
}

func (o opCheck) kind(ec *errCode) kernel.Code {
	if ec == ecMapOpUnsupported || ec == ecMapOpFunc {
		return kernel.CodeUnsupported
	}
	return kernel.CodeInvalidValue
}

// checkOp checks one operation against the columns of its input, and gives the columns of its output. Every mistake in it is
// told, not the first only.
func checkOp(c *collector, r Refinement, ri, index int, cols []string) []string {
	op := r.Ops[index]
	o := opCheck{c: c, ref: r, n: index + 1, at: ptr("refinements", ri, "ops", index)}
	switch op.Op {
	case OpFilter:
		o.inputColumn("column", op.Column, cols)
		if !op.NotEmpty && len(op.In) == 0 && len(op.NotIn) == 0 {
			o.add(ecMapOpFilter, "op", Params{}, "a filter needs a test: not_empty, in or not_in")
		}
	case OpFillEmpty:
		o.inputColumn("column", op.Column, cols)
		if op.Value == "" {
			o.add(ecMapOpFill, "value", Params{}, "fill_empty needs a value")
		}
	case OpReplace:
		o.inputColumn("column", op.Column, cols)
		o.checkFunc(op)
	case OpSplitColumn, OpSelectRename, OpCast, OpRegexExtract, OpConcat, OpLookupReplace:
		return o.checkColumnOp(op, cols)
	case OpExpandRows, OpPivot, OpJoin, OpUnion, OpDedupe:
		o.arg("op", "%s makes a derived dataset and has to be the first operation of its refinement: put it in a refinement of its own and read that one", op.Op)
	default:
		o.add(ecMapOpUnsupported, "op", Params{"op": op.Op, "supported": SupportedOps},
			"operation %q is not in this build (%s)", op.Op, strings.Join(SupportedOps, ", "))
	}
	return cols
}

// inputColumn tells a column the input does not have.
func (o opCheck) inputColumn(field, name string, cols []string) bool {
	if slices.Contains(cols, name) {
		return true
	}
	o.add(ecMapOpColumn, field, Params{"column": name, "columns": cols}, "column %q is not in the input", name)
	return false
}

func (o opCheck) checkFunc(op Op) {
	switch op.Func {
	case FuncTrim, FuncLower, FuncUpper:
	case FuncMap:
		if len(op.Map) == 0 {
			o.add(ecMapOpMap, "map", Params{}, "the map function needs a map")
		}
	default:
		o.add(ecMapOpFunc, "function", Params{"function": op.Func, "supported": []string{FuncTrim, FuncLower, FuncUpper, FuncMap}},
			"function %q is not in the closed list (trim, lower, upper, map)", op.Func)
	}
}

// keep says whether a row passes the filter of an operation. The spaces at both ends of the cell and of the listed
// values are of no account (as for not_empty and for the natural key), so "on " is in ["on"] (ADR-0052).
func (op Op) keep(cell string) bool {
	trimmed := strings.TrimSpace(cell)
	switch {
	case op.NotEmpty && trimmed == "":
		return false
	case len(op.In) > 0 && !listed(op.In, trimmed):
		return false
	case len(op.NotIn) > 0 && listed(op.NotIn, trimmed):
		return false
	}
	return true
}

// listed tells whether a value is one of the listed values, the spaces at the ends of the listed ones set aside.
func listed(list []string, trimmed string) bool {
	return slices.ContainsFunc(list, func(v string) bool { return strings.TrimSpace(v) == trimmed })
}

// rewrite gives the cell after a fill or a replace.
func (op Op) rewrite(cell string) string {
	switch op.Op {
	case OpFillEmpty:
		if strings.TrimSpace(cell) == "" {
			return op.Value
		}
	case OpReplace:
		switch op.Func {
		case FuncTrim:
			return strings.TrimSpace(cell)
		case FuncLower:
			return strings.ToLower(cell)
		case FuncUpper:
			return strings.ToUpper(cell)
		case FuncMap:
			if to, ok := op.Map[cell]; ok {
				return to
			}
		}
	}
	return cell
}

// refineRows runs the operations of a refinement over rows. The rows it drops are returned by key with the
// operation that dropped them (the row count of pipeline.md 7 says "filtered by a rule", and which). A dropped row
// is not used for anything: it makes no object and gives no value, and an object only such rows held is closed
// (ADR-0170). Rows are copied only when a cell changes, so the input is never touched.
func refineRows(r Refinement, rows []Row) (kept []Row, dropped map[string]string) {
	dropped = map[string]string{}
	kept = rows
	for i, op := range r.Ops {
		next := make([]Row, 0, len(kept))
		for _, row := range kept {
			if op.Op == OpFilter {
				if op.keep(row.Fields[op.Column]) {
					next = append(next, row)
				} else {
					dropped[row.Key] = r.ID + "#" + itoa(i+1)
				}
				continue
			}
			next = append(next, op.apply(row))
		}
		kept = next
	}
	return kept, dropped
}

// apply gives the row after an operation that rewrites cells or makes columns (everything but a filter).
func (op Op) apply(row Row) Row {
	switch op.Op {
	case OpFillEmpty, OpReplace:
		return op.rewritten(row, row.Fields[op.Column])
	}
	return op.applyColumns(row)
}

// rewritten gives the row after a fill or a replace of its cell.
func (op Op) rewritten(row Row, cell string) Row {
	if to := op.rewrite(cell); to != cell {
		return row.with(op.Column, to)
	}
	return row
}
