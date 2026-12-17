package ingest

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
)

// SkipNoKey is the reason a row is passed over when its natural key columns are all empty and the dataset says to
// leave such rows out; the count is skipped_no_key in the summary line.
const SkipNoKey = "no_key"

// keySep joins the values of a natural key of more than one column.
const keySep = "\x1f"

func itoa(n int) string { return strconv.Itoa(n) }

// Row is one record of a dataset: the cells by column name and the natural key that names it.
type Row struct {
	Key  string
	Line int
	// Where says where the row is when a line number does not: the range of the row on its sheet (Servers!A12:F12).
	Where  string
	Fields map[string]string
	// Issues are the cells of the row that gave no value (workbooks only). They are reported when the row is known not
	// to be a row a rule filtered out: a cell of such a row is nobody's concern (ADR-0055).
	Issues []CellIssue
}

// with returns a copy of the row with one cell changed.
func (r Row) with(column, value string) Row {
	f := make(map[string]string, len(r.Fields))
	for k, v := range r.Fields {
		f[k] = v
	}
	f[column] = value
	r.Fields = f
	return r
}

// Unreadable is a line that could not become a row. It is counted and kept for a sample; it is never dropped
// without a trace (ingestion.md 3.4).
type Unreadable struct {
	Line int
	// Where is the cell that made the row unreadable, for a workbook (Servers!B12).
	Where  string
	Reason string
	// Detail is the phrase that follows the reason in the words of a report, with the place in the line when the parser has one (the reason alone is a code).
	// It is not part of the JSON of a table: the table is what the parser read, and the words are the report's.
	Detail string `json:"-"`
	// Column is the natural key column that gave no value, for a row that is unreadable for that reason. AllEmpty is
	// true when every natural key column of the row is empty, the row ignore_rows_without_key would leave out.
	Column   string
	AllEmpty bool
}

// Table is what parsing a capture gives: the rows read and the lines that could not be read.
type Table struct {
	Rows       []Row
	Unreadable []Unreadable
	// Missing lists the declared columns a CSV header does not have. A table with any is a changed shape and is
	// not used (ingestion.md 9.1).
	Missing []string
	// Extra lists the header names no column of the dataset reads.
	Extra []string
	// Reason says why a table is unusable when it is not for a missing column (a sheet the workbook does not have).
	Reason string
	// Header is the names of the header the parser read (blank names left out) and HeaderRow the row of a sheet
	// they were read from, so a message about missing columns can say what the file has. Hint is what the parser
	// noticed about why the header may not be the one meant (a CSV that uses another delimiter).
	Header    []string
	HeaderRow int
	Hint      string
	// Sheet, SheetState and the counts that follow are those of a workbook: which sheet was read, whether it is
	// hidden, how many hidden rows and hidden mapped columns were read, what was passed over and why, and the cells
	// that gave no value.
	Sheet          string
	SheetState     string
	HiddenRowsRead int
	HiddenColsRead int
	Skipped        map[string]int
	CellIssues     []CellIssue
	// OverRows is true when the file has more data rows than the limit it was read with: the reading stopped one
	// row over the limit, and what was read is not to be used (ADR-0052).
	OverRows bool
}

// Received is every data line of the capture, read or not.
func (t Table) Received() int { return len(t.Rows) + len(t.Unreadable) }

// Parse turns the bytes of a capture into a table by the parser of the dataset. It is a function of the bytes and
// the dataset: the same file gives the same table.
func Parse(d Dataset, data []byte) Table { return ParseLimited(d, data, 0) }

// ParseLimited is Parse that stops at the first row over maxRows data rows (read or unreadable) and says so in
// OverRows, so a file with more rows than a run may hold is never held whole in memory. 0 is no limit.
func ParseLimited(d Dataset, data []byte, maxRows int) Table {
	if d.Parser == ParserCSV {
		return parseCSV(d, data, maxRows)
	}
	if d.Parser == ParserLines {
		return parseTextLines(d, data, maxRows)
	}
	return parseJSONLines(d, data, maxRows)
}

// over tells whether the table already has more rows than the limit, and marks it when it does.
func (t *Table) over(maxRows int) bool {
	if maxRows > 0 && t.Received() > maxRows {
		t.OverRows = true
	}
	return t.OverRows
}

func parseCSV(d Dataset, data []byte, maxRows int) Table {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = d.comma()
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	var t Table
	header, err := r.Read()
	if err != nil {
		if !errors.Is(err, io.EOF) {
			t.Unreadable = append(t.Unreadable, Unreadable{Line: 1, Reason: "unreadable_header"})
		}
		t.Missing = requiredColumns(d)
		return t
	}
	idx, missing := csvIndex(d, header)
	t.Missing = missing
	t.Extra = extraHeader(d, header)
	t.Header = nonBlank(header)
	if len(missing) > 0 {
		t.Hint = delimiterHint(header, r.Comma)
		return t
	}
	for {
		if t.over(maxRows) {
			return t
		}
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			return t
		}
		line, _ := r.FieldPos(0)
		if err != nil {
			t.Unreadable = append(t.Unreadable, Unreadable{Line: line, Reason: "malformed_csv"})
			continue
		}
		if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
			continue
		}
		if len(rec) != len(header) {
			t.Unreadable = append(t.Unreadable, Unreadable{Line: line, Reason: "wrong_field_count"})
			continue
		}
		t.addRow(d, line, csvFields(d, idx, rec))
	}
}

// csvFields picks the declared columns out of one record.
func csvFields(d Dataset, idx map[string]int, rec []string) map[string]string {
	fields := make(map[string]string, len(d.Columns))
	for _, c := range d.Columns {
		if i, ok := idx[c.Name]; ok {
			fields[c.Name] = rec[i]
		}
	}
	return fields
}

func requiredColumns(d Dataset) []string {
	var out []string
	for _, c := range d.Columns {
		if !c.Optional {
			out = append(out, c.Name)
		}
	}
	return out
}

// csvIndex finds, for every column, the position in the header of the first path that is there.
func csvIndex(d Dataset, header []string) (map[string]int, []string) {
	idx := map[string]int{}
	var missing []string
	for _, c := range d.Columns {
		found := false
		for _, p := range c.Paths {
			if i := slices.Index(header, p); i >= 0 {
				idx[c.Name], found = i, true
				break
			}
		}
		if !found && !c.Optional {
			missing = append(missing, c.Name)
		}
	}
	return idx, missing
}

func extraHeader(d Dataset, header []string) []string {
	var out []string
	for _, h := range header {
		known := false
		for _, c := range d.Columns {
			known = known || slices.Contains(c.Paths, h)
		}
		if !known {
			out = append(out, h)
		}
	}
	return out
}

// naturalKeyOf tidies the natural key cells of a row. It returns the parts, the first column that is empty (or "")
// and whether every column is empty.
func naturalKeyOf(d Dataset, fields map[string]string) (parts []string, empty string, all bool) {
	parts = make([]string, len(d.NaturalKey))
	all = true
	for i, k := range d.NaturalKey {
		parts[i] = strings.TrimSpace(fields[k])
		if parts[i] == "" && empty == "" {
			empty = k
		}
		all = all && parts[i] == ""
	}
	return parts, empty, all
}

// skip counts a row that was passed over with its reason; it is no part of the rows received.
func (t *Table) skip(reason string) {
	if t.Skipped == nil {
		t.Skipped = map[string]int{}
	}
	t.Skipped[reason]++
}

// addRow stores a row when its natural key is complete; a row without one cannot be a raw record. A row whose key
// columns are all empty is passed over without a word when the dataset says so (ignore_rows_without_key).
func (t *Table) addRow(d Dataset, line int, fields map[string]string) {
	parts, empty, all := naturalKeyOf(d, fields)
	if empty != "" {
		if all && d.IgnoreRowsWithoutKey {
			t.skip(SkipNoKey)
			return
		}
		t.Unreadable = append(t.Unreadable, Unreadable{Line: line, Reason: "missing_natural_key", Column: empty, AllEmpty: all})
		return
	}
	t.Rows = append(t.Rows, Row{Key: strings.Join(parts, keySep), Line: line, Fields: fields})
}

func parseJSONLines(d Dataset, data []byte, maxRows int) Table {
	var t Table
	br := bufio.NewReader(bytes.NewReader(data))
	for line := 1; ; line++ {
		text, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(text)) > 0 {
			t.jsonLine(d, line, text)
		}
		if err != nil || t.over(maxRows) {
			return t
		}
	}
}

func (t *Table) jsonLine(d Dataset, line int, text []byte) {
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil || dec.More() {
		t.Unreadable = append(t.Unreadable, Unreadable{Line: line, Reason: ReasonInvalidJSON, Detail: jsonFailure(err, dec, len(bytes.TrimRight(text, "\r\n")))})
		return
	}
	fields := make(map[string]string, len(d.Columns))
	for _, c := range d.Columns {
		for _, p := range c.Paths {
			v, ok, many := Path(segmentsOf(p)).PickChecked(doc)
			if many {
				t.Unreadable = append(t.Unreadable, Unreadable{Line: line, Reason: ReasonAmbiguousPath + ": more than one element of an array has the key that the path of column " + strconv.Quote(c.Name) + " asks for with [?name=value]"})
				return
			}
			if ok {
				fields[c.Name] = v
				break
			}
		}
	}
	t.addRow(d, line, fields)
}
