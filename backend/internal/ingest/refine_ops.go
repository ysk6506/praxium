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
		o.inputColumn("column", op.Column, cols)
		if op.Separator == "" {
			o.arg("separator", "split_column needs a separator")
		}
		if len(op.Into) < 2 {
			o.arg("into", "split_column needs at least two columns to cut the cell into")
		}
		return o.newColumns(cols, op.Into)
	case OpSelectRename:
		return o.checkSelectRename(op, cols)
	case OpCast:
		o.inputColumn("column", op.Column, cols)
		if !slices.Contains(castTypes, op.To) {
			o.arg("to", "cast to %q: the value types are %s", op.To, strings.Join(castTypes, ", "))
		}
	case OpRegexExtract:
		o.inputColumn("column", op.Column, cols)
		groups := -1
		if re, err := compiledPattern(op.Pattern); err != nil {
			o.arg("pattern", "the pattern does not compile: %s", err)
		} else {
			groups = re.NumSubexp()
		}
		if groups == 0 {
			o.arg("pattern", "the pattern has no group (...) to take a value from")
		} else if groups > 0 && groups != len(op.Into) {
			o.arg("into", "the pattern has %d groups and into names %d columns: one column for each group, in order", groups, len(op.Into))
		}
		return o.newColumns(cols, op.Into)
	case OpConcat:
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
	case OpLookupReplace:
		o.inputColumn("column", op.Column, cols)
		if len(op.Table) == 0 {
			o.arg("table", "lookup_replace needs a table to look the cell up in")
		}
		if len(op.Into) > 1 {
			o.arg("into", "lookup_replace makes at most one column")
		}
		return o.newColumns(cols, op.Into)
	}
	return cols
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
	renamed := make([]string, 0, len(kept))
	for _, name := range kept {
		renamed = append(renamed, name)
	}
	for _, from := range sortedNames(op.Rename) {
		i := slices.Index(kept, from)
		if i < 0 {
			o.arg("rename", "rename names column %q, which is not one of the columns kept", from)
			continue
		}
		to := op.Rename[from]
		if strings.TrimSpace(to) == "" {
			o.arg("rename", "column %q cannot be renamed to an empty name", from)
			continue
		}
		renamed[i] = to
	}
	seen := map[string]bool{}
	for _, name := range renamed {
		if seen[name] {
			o.add(ecMapOpInto, "rename", Params{"column": name}, "column %q would be the name of two columns", name)
		}
		seen[name] = true
	}
	return renamed
}

// unusedFields tells a field the operation does not read: it would be taken for something that works and do nothing.
func (o opCheck) unusedFields(op Op) {
	used := map[string][]string{
		OpSplitColumn:   {"column", "separator", "into"},
		OpSelectRename:  {"columns", "rename"},
		OpCast:          {"column", "to"},
		OpRegexExtract:  {"column", "pattern", "into"},
		OpConcat:        {"columns", "separator", "into"},
		OpLookupReplace: {"column", "table", "default", "into"},
	}[op.Op]
	set := map[string]bool{
		"column": op.Column != "", "in": len(op.In) > 0, "not_in": len(op.NotIn) > 0, "not_empty": op.NotEmpty, "value": op.Value != "",
		"function": op.Func != "", "map": len(op.Map) > 0, "separator": op.Separator != "", "into": len(op.Into) > 0, "columns": len(op.Columns) > 0,
		"rename": len(op.Rename) > 0, "pattern": op.Pattern != "", "to": op.To != "", "table": len(op.Table) > 0, "default": op.Default != nil,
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
		parts := strings.SplitN(row.Fields[op.Column], op.Separator, len(op.Into))
		return row.withCells(op.Into, func(i int) string {
			if i < len(parts) {
				return strings.TrimSpace(parts[i])
			}
			return ""
		})
	case OpSelectRename:
		return row.selectRename(op)
	case OpCast:
		if to := castText(op.To, row.Fields[op.Column]); to != row.Fields[op.Column] {
			return row.with(op.Column, to)
		}
	case OpRegexExtract:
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
	case OpConcat:
		parts := make([]string, len(op.Columns))
		for i, name := range op.Columns {
			if parts[i] = strings.TrimSpace(row.Fields[name]); parts[i] == "" {
				return row.with(op.Into[0], "") // a part that is missing makes no value: half a name is not a name
			}
		}
		return row.with(op.Into[0], strings.Join(parts, op.Separator))
	case OpLookupReplace:
		return op.lookup(row)
	}
	return row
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
	switch to {
	case "integer":
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			return strconv.FormatInt(n, 10)
		}
		if f, err := strconv.ParseFloat(text, 64); err == nil && f == float64(int64(f)) { // 12.0 of a sheet
			return strconv.FormatInt(int64(f), 10)
		}
	case "number":
		if f, err := strconv.ParseFloat(text, 64); err == nil {
			return strconv.FormatFloat(f, 'f', -1, 64)
		}
	case "boolean":
		switch strings.ToLower(text) {
		case "true", "yes", "y", "1", "on":
			return "true"
		case "false", "no", "n", "0", "off":
			return "false"
		}
	case "time":
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, text); err == nil {
				return t.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
			}
		}
	default:
		if id, ok := castTypeIDs()[to]; ok {
			if tidy, err := model.NormalizeValue(id, text); err == nil {
				return tidy
			}
		}
	}
	return cell
}
