package ingest

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The operations that make or change columns (REQ-115). Each reads one row and gives one row, so it needs no state
// between rows and a refinement made of them runs the same row by row and over many rows at once (pipeline.md 2.2,
// class "a record alone"). A column an operation makes has to be new: it never writes over a column of the input, so
// the mistake of a name that is already used is told when the mapping is compiled, not found in the data.

// castTypes are the value types cast writes, the ones whose tidy text is the same whatever the property that reads it.
var castTypes = []string{"integer", "number", "boolean", "time", "ipv4_address", "mac_address", "serial_number", "fqdn"}

// checkColumnOp checks one of the operations that make or change columns, and gives the columns of its output.
func (o opCheck) checkColumnOp(op Op, cols []string) []string {
	o.unusedFields(op)
	switch op.Op {
	case OpSplitColumn:
		return o.checkSplit(op, cols)
	case OpSelectRename:
		return o.checkSelectRename(op, cols)
	case OpCast:
		o.inputColumn("column", op.Column, cols)
		if !slices.Contains(castTypes, op.To) {
			o.arg("to", "cast to %q: the value types are %s", op.To, strings.Join(castTypes, ", "))
		}
	case OpRegexExtract:
		return o.checkRegex(op, cols)
	case OpConcat:
		return o.checkConcat(op, cols)
	case OpLookupReplace:
		return o.checkLookup(op, cols)
	}
	return cols
}

func (o opCheck) checkSplit(op Op, cols []string) []string {
	o.inputColumn("column", op.Column, cols)
	if op.Separator == "" {
		o.arg("separator", "split_column needs a separator")
	}
	if len(op.Into) < 2 {
		o.arg("into", "split_column needs at least two columns to cut the cell into")
	}
	return o.newColumns(cols, op.Into)
}

func (o opCheck) checkRegex(op Op, cols []string) []string {
	o.inputColumn("column", op.Column, cols)
	re, err := compiledPattern(op.Pattern)
	switch {
	case err != nil:
		o.arg("pattern", "the pattern does not compile: %s", err)
	case re.NumSubexp() == 0:
		o.arg("pattern", "the pattern has no group (...) to take a value from")
	case re.NumSubexp() != len(op.Into):
		o.arg("into", "the pattern has %d groups and into names %d columns: one column for each group, in order", re.NumSubexp(), len(op.Into))
	}
	return o.newColumns(cols, op.Into)
}

func (o opCheck) checkConcat(op Op, cols []string) []string {
	if len(op.Columns) < 2 {
		o.arg("columns", "concat joins at least two columns")
	}
	for _, name := range op.Columns {
		o.inputColumn("columns", name, cols)
	}
	if len(op.Into) != 1 {
		o.arg("into", "concat makes one column: name it in into")
	}
	return o.newColumns(cols, op.Into)
}

func (o opCheck) checkLookup(op Op, cols []string) []string {
	o.inputColumn("column", op.Column, cols)
	if len(op.Table) == 0 {
		o.arg("table", "lookup_replace needs a table to look the cell up in")
	}
	if len(op.Into) > 1 {
		o.arg("into", "lookup_replace makes at most one column")
	}
	return o.newColumns(cols, op.Into)
}

func (o opCheck) arg(field, format string, args ...any) {
	o.add(ecMapOpArg, field, Params{"op": o.op(), "field": field}, format, args...)
}

func (o opCheck) op() string { return o.ref.Ops[o.n-1].Op }

// newColumns adds the columns an operation makes to the columns of its input; a name that is empty, used twice or already a column is told.
func (o opCheck) newColumns(cols, into []string) []string {
	out := slices.Clone(cols)
	for _, name := range into {
		switch {
		case strings.TrimSpace(name) == "":
			o.arg("into", "a column cannot have an empty name")
		case slices.Contains(out, name):
			o.add(ecMapOpInto, "into", Params{"column": name}, "column %q already exists: an operation makes new columns and never writes over one", name)
		default:
			out = append(out, name)
		}
	}
	return out
}

func (o opCheck) checkSelectRename(op Op, cols []string) []string {
	if len(op.Columns) == 0 && len(op.Rename) == 0 {
		o.arg("columns", "select_rename needs columns to keep or a rename")
	}
	kept := slices.Clone(cols)
	if len(op.Columns) > 0 {
		kept = nil
		for _, name := range op.Columns {
			if o.inputColumn("columns", name, cols) && !slices.Contains(kept, name) {
				kept = append(kept, name)
			}
		}
	}
	renamed := o.renameKept(op, kept)
	seen := map[string]bool{}
	for _, name := range renamed {
		if seen[name] {
			o.add(ecMapOpInto, "rename", Params{"column": name}, "column %q would be the name of two columns", name)
		}
		seen[name] = true
	}
	return renamed
}

// renameKept gives the kept columns under their new names, and tells a rename of a column that is not kept or to an empty name.
func (o opCheck) renameKept(op Op, kept []string) []string {
	renamed := slices.Clone(kept)
	for _, from := range sortedNames(op.Rename) {
		i := slices.Index(kept, from)
		switch to := op.Rename[from]; {
		case i < 0:
			o.arg("rename", "rename names column %q, which is not one of the columns kept", from)
		case strings.TrimSpace(to) == "":
			o.arg("rename", "column %q cannot be renamed to an empty name", from)
		default:
			renamed[i] = to
		}
	}
	return renamed
}

// opReads is what each operation that makes or changes columns reads besides the column it names (op and the fields that none of the
// others read are for every operation). The catalog of the operations (OpCatalog) tells it to a screen, so the check and the screen
// have one list.
var opReads = map[string][]string{
	OpSplitColumn:   {"column", "separator", "into"},
	OpSelectRename:  {"columns", "rename"},
	OpCast:          {"column", "to"},
	OpRegexExtract:  {"column", "pattern", "into"},
	OpConcat:        {"columns", "separator", "into"},
	OpLookupReplace: {"column", "table", "default", "into"},
	OpExpandRows:    {"column", "separator", "into"},
	OpPivot:         {"group_by", "pivot_column", "value_column", "pivot_values", "into"},
	OpJoin:          {"with", "on", "kind", "columns", "rename"},
	OpUnion:         {"inputs"},
	OpDedupe:        {"columns", "order_by", "keep"},
}

// unusedFields tells a field the operation does not read: it would be taken for something that works and do nothing.
func (o opCheck) unusedFields(op Op) {
	used := opReads[op.Op]
	set := map[string]bool{
		"column": op.Column != "", "in": len(op.In) > 0, "not_in": len(op.NotIn) > 0, "not_empty": op.NotEmpty, "value": op.Value != "",
		"function": op.Func != "", "map": len(op.Map) > 0, "separator": op.Separator != "", "into": len(op.Into) > 0, "columns": len(op.Columns) > 0,
		"rename": len(op.Rename) > 0, "pattern": op.Pattern != "", "to": op.To != "", "table": len(op.Table) > 0, "default": op.Default != nil,
		"with": op.With != "", "inputs": len(op.Inputs) > 0, "on": len(op.On) > 0, "kind": op.Kind != "", "group_by": len(op.GroupBy) > 0,
		"pivot_column": op.PivotColumn != "", "value_column": op.ValueColumn != "", "pivot_values": len(op.PivotValues) > 0, "order_by": op.OrderBy != "", "keep": op.Keep != "",
	}
	for _, field := range sortedNames(set) {
		if set[field] && !slices.Contains(used, field) {
			o.arg(field, "%s does not read %q (it reads %s)", op.Op, field, strings.Join(used, ", "))
		}
	}
}

func sortedNames[V any](m map[string]V) []string {
	keys := slices.Collect(maps.Keys(m))
	slices.Sort(keys)
	return keys
}

// patterns keeps the expressions that were compiled, by their text: a refinement runs an operation for every row.
var patterns sync.Map

func compiledPattern(text string) (*regexp.Regexp, error) {
	if re, ok := patterns.Load(text); ok {
		return re.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile(text)
	if err != nil {
		return nil, err
	}
	patterns.Store(text, re)
	return re, nil
}

// applyColumns gives the row after an operation that makes or changes columns.
func (op Op) applyColumns(row Row) Row {
	switch op.Op {
	case OpSplitColumn:
		return op.split(row)
	case OpSelectRename:
		return row.selectRename(op)
	case OpCast:
		if to := castText(op.To, row.Fields[op.Column]); to != row.Fields[op.Column] {
			return row.with(op.Column, to)
		}
	case OpRegexExtract:
		return op.extract(row)
	case OpConcat:
		return op.concat(row)
	case OpLookupReplace:
		return op.lookup(row)
	}
	return row
}

func (op Op) split(row Row) Row {
	parts := strings.SplitN(row.Fields[op.Column], op.Separator, len(op.Into))
	return row.withCells(op.Into, func(i int) string {
		if i < len(parts) {
			return strings.TrimSpace(parts[i])
		}
		return ""
	})
}

func (op Op) extract(row Row) Row {
	re, err := compiledPattern(op.Pattern)
	if err != nil {
		return row
	}
	found := re.FindStringSubmatch(row.Fields[op.Column])
	return row.withCells(op.Into, func(i int) string {
		if found != nil && i+1 < len(found) {
			return found[i+1]
		}
		return ""
	})
}

// concat joins the columns; a part that is missing makes no value: half a name is not a name.
func (op Op) concat(row Row) Row {
	parts := make([]string, len(op.Columns))
	for i, name := range op.Columns {
		if parts[i] = strings.TrimSpace(row.Fields[name]); parts[i] == "" {
			return row.with(op.Into[0], "")
		}
	}
	return row.with(op.Into[0], strings.Join(parts, op.Separator))
}

// lookup gives the row after a lookup_replace: an empty cell has nothing to look up and stays empty, a cell the table has
// becomes its entry, any other becomes the default when there is one and stays what it was when not (an empty cell
// of the new column, when the operation makes one).
func (op Op) lookup(row Row) Row {
	cell := row.Fields[op.Column]
	key := strings.TrimSpace(cell)
	result, found := op.Table[key]
	switch {
	case key == "":
		result, found = "", true
	case !found && op.Default != nil:
		result, found = *op.Default, true
	}
	if len(op.Into) == 1 {
		if !found {
			result = ""
		}
		return row.with(op.Into[0], result)
	}
	if found && result != cell {
		return row.with(op.Column, result)
	}
	return row
}

// withCells gives a copy of the row with the cells of the columns set, the value of each from its place in the list.
func (r Row) withCells(columns []string, value func(i int) string) Row {
	f := make(map[string]string, len(r.Fields)+len(columns))
	maps.Copy(f, r.Fields)
	for i, name := range columns {
		f[name] = value(i)
	}
	r.Fields = f
	return r
}

// selectRename gives a copy of the row with only the columns kept, under their new names.
func (r Row) selectRename(op Op) Row {
	f := make(map[string]string, len(r.Fields))
	keep := func(name string) {
		to := name
		if renamed, ok := op.Rename[name]; ok {
			to = renamed
		}
		f[to] = r.Fields[name]
	}
	if len(op.Columns) == 0 {
		for name := range r.Fields {
			keep(name)
		}
	}
	for _, name := range op.Columns {
		keep(name)
	}
	r.Fields = f
	return r
}

var castTypeIDs = sync.OnceValue(func() map[string]model.ValueTypeID {
	out := map[string]model.ValueTypeID{}
	for _, name := range []string{"ipv4_address", "mac_address", "serial_number", "fqdn"} {
		if id, err := kernel.ParseID[model.ValueTypeKind]("vt." + name); err == nil {
			out[name] = id
		}
	}
	return out
})

// castText gives the tidy text of a cell for a value type of castTypes. A cell that is no such value is left as it is, so
// that the attribute that reads it tells the cell as wrong, with its place, instead of the refinement hiding it.
func castText(to, cell string) string {
	text := strings.TrimSpace(cell)
	if text == "" {
		return cell
	}
	cast := map[string]func(string) (string, bool){"integer": castInteger, "number": castNumber, "boolean": castBoolean, "time": castTime}[to]
	if cast == nil {
		cast = func(t string) (string, bool) { return castNamed(to, t) }
	}
	if tidy, ok := cast(text); ok {
		return tidy
	}
	return cell
}

func castInteger(text string) (string, bool) {
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return strconv.FormatInt(n, 10), true
	}
	if f, err := strconv.ParseFloat(text, 64); err == nil && f == float64(int64(f)) { // 12.0 of a sheet
		return strconv.FormatInt(int64(f), 10), true
	}
	return "", false
}

func castNumber(text string) (string, bool) {
	f, err := strconv.ParseFloat(text, 64)
	return strconv.FormatFloat(f, 'f', -1, 64), err == nil
}

func castBoolean(text string) (string, bool) {
	switch strings.ToLower(text) {
	case "true", "yes", "y", "1", "on":
		return "true", true
	case "false", "no", "n", "0", "off":
		return "false", true
	}
	return "", false
}

func castTime(text string) (string, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, text); err == nil {
			return t.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano), true
		}
	}
	return "", false
}

func castNamed(to, text string) (string, bool) {
	id, ok := castTypeIDs()[to]
	if !ok {
		return "", false
	}
	tidy, err := model.NormalizeValue(id, text)
	return tidy, err == nil
}
