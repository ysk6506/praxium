package ingest

import (
	"bufio"
	"bytes"
	"regexp"
	"slices"
	"strings"
)

// The lines parser (REQ-228): a text file that is not a table, such as a log, where each line has the same shape, is read by a
// template of one line. The template is literal text with places for the values written {name}, {name:word} (no space inside) or
// {name:number}; a space of the template matches any run of white space; {{ and }} are the characters { and } themselves. The
// template is compiled to one anchored regular expression of the standard library (RE2), so a line is matched in time that
// grows with its length and not with the template. A line that is blank is passed over; a line that does not match is unreadable
// (reason line_not_matching). The names of the places are the paths of the columns (a column with no path reads its own name).

const (
	// ParserLines is the parser of text lines read by a line_template.
	ParserLines = "lines"
	// MaxLineTemplate and MaxLinePlaces bound the template, so a definition cannot make a huge expression.
	MaxLineTemplate = 1000
	MaxLinePlaces   = 64
	// MaxLineBytes is the longest line that is matched; a longer line is unreadable.
	MaxLineBytes = 1 << 20

	// ReasonLineNotMatching is the reason of a line that does not have the shape of the template.
	ReasonLineNotMatching = "line_not_matching"
)

// LineTemplate is a compiled line template.
type LineTemplate struct {
	re    *regexp.Regexp
	names []string
}

// Names are the names of the places, in the order they are written.
func (t *LineTemplate) Names() []string { return t.names }

// LineTemplateError says why a template is not one, and where (the offset of the character in the text).
type LineTemplateError struct {
	Reason string
	At     int
}

func (e *LineTemplateError) Error() string { return e.Reason + " (at character " + itoa(e.At) + ")" }

const (
	placeAny    = `(.+?)`
	placeWord   = `(\S+)`
	placeNumber = `([-+]?[0-9]+(?:[.,][0-9]+)*)`
)

// CompileLineTemplate turns the text of a line_template into a matcher, or says what is wrong with it.
func CompileLineTemplate(text string) (*LineTemplate, error) {
	if strings.TrimSpace(text) == "" {
		return nil, &LineTemplateError{Reason: "the template is empty"}
	}
	if len(text) > MaxLineTemplate {
		return nil, &LineTemplateError{Reason: "the template is longer than " + itoa(MaxLineTemplate) + " bytes"}
	}
	b := &tplScan{t: &LineTemplate{}}
	b.re.WriteString(`^`)
	for i := 0; i < len(text); i++ {
		last, err := b.step(text, i)
		if err != nil {
			return nil, err
		}
		i = last
	}
	return b.finish()
}

// tplScan is the state of reading a template: the expression made so far, the literal text not yet written into it, and what the last thing read was.
type tplScan struct {
	re        strings.Builder
	lit       strings.Builder
	t         *LineTemplate
	prevPlace bool
	space     bool
}

// step reads what begins at text[i] and gives the index of the last byte it used.
func (b *tplScan) step(text string, i int) (int, error) {
	ch := text[i]
	switch {
	case ch == ' ' || ch == '\t':
		b.blank()
	case (ch == '{' || ch == '}') && i+1 < len(text) && text[i+1] == ch:
		b.literal(ch)
		return i + 1, nil
	case ch == '{':
		return b.place(text, i)
	case ch == '}':
		return i, &LineTemplateError{Reason: "a } with no { before it; write }} for the character }", At: i}
	default:
		b.literal(ch)
	}
	return i, nil
}

func (b *tplScan) flush() {
	if b.lit.Len() > 0 {
		b.re.WriteString(regexp.QuoteMeta(b.lit.String()))
		b.lit.Reset()
	}
}

func (b *tplScan) literal(ch byte) {
	b.lit.WriteByte(ch)
	b.prevPlace, b.space = false, false
}

// blank is a space of the template: any run of white space.
func (b *tplScan) blank() {
	if !b.space {
		b.flush()
		b.re.WriteString(`\s+`)
		b.space = true
	}
	b.prevPlace = false
}

// place reads the place that begins at text[i] ({).
func (b *tplScan) place(text string, i int) (int, error) {
	end := strings.IndexByte(text[i:], '}')
	if end < 0 {
		return i, &LineTemplateError{Reason: "a { has no } after it; write {{ for the character {", At: i}
	}
	if b.prevPlace && !b.space && b.lit.Len() == 0 {
		return i, &LineTemplateError{Reason: "two places follow each other with nothing between them, so where the first ends is not known", At: i}
	}
	pat, name, err := linePlace(text[i+1:i+end], i)
	if err != nil {
		return i, err
	}
	if slices.Contains(b.t.names, name) {
		return i, &LineTemplateError{Reason: "the place " + name + " is written twice", At: i}
	}
	if len(b.t.names) >= MaxLinePlaces {
		return i, &LineTemplateError{Reason: "more than " + itoa(MaxLinePlaces) + " places", At: i}
	}
	b.flush()
	b.re.WriteString(pat)
	b.t.names = append(b.t.names, name)
	b.prevPlace, b.space = true, false
	return i + end, nil
}

func (b *tplScan) finish() (*LineTemplate, error) {
	b.flush()
	if len(b.t.names) == 0 {
		return nil, &LineTemplateError{Reason: "the template has no place {name} to read a value into"}
	}
	b.re.WriteString(`$`)
	var err error
	if b.t.re, err = regexp.Compile(b.re.String()); err != nil {
		return nil, &LineTemplateError{Reason: "the template cannot be matched"}
	}
	return b.t, nil
}

// linePlace reads the inside of a place: name or name:word or name:number.
func linePlace(in string, at int) (pattern, name string, err error) {
	name, kind, typed := strings.Cut(in, ":")
	if !lineName.MatchString(name) {
		return "", "", &LineTemplateError{Reason: "the name of a place is letters, digits and _, and begins with a letter or _", At: at}
	}
	switch {
	case !typed:
		return placeAny, name, nil
	case kind == "word":
		return placeWord, name, nil
	case kind == "number":
		return placeNumber, name, nil
	}
	return "", "", &LineTemplateError{Reason: "the kind of a place is word or number, or nothing", At: at}
}

var lineName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Match gives the values of a line by the names of the places, or false when the line has not the shape.
func (t *LineTemplate) Match(line []byte) (map[string]string, bool) {
	m := t.re.FindSubmatch(line)
	if m == nil {
		return nil, false
	}
	out := make(map[string]string, len(t.names))
	for i, n := range t.names {
		out[n] = string(m[i+1])
	}
	return out, true
}

// lineTemplateOf compiles the template of a dataset; a dataset that passed the checks always has one.
func lineTemplateOf(d Dataset) *LineTemplate {
	t, _ := CompileLineTemplate(d.LineTemplate)
	return t
}

// textLine puts one line of a file read by a template into the table: blank lines are passed over, a line that does not match is unreadable.
func (t *Table) textLine(d Dataset, tpl *LineTemplate, line int, text []byte) {
	text = bytes.TrimRight(text, "\r\n")
	if len(bytes.TrimSpace(text)) == 0 {
		return
	}
	if tpl == nil || len(text) > MaxLineBytes {
		t.Unreadable = append(t.Unreadable, Unreadable{Line: line, Reason: ReasonLineNotMatching})
		return
	}
	values, ok := tpl.Match(text)
	if !ok {
		t.Unreadable = append(t.Unreadable, Unreadable{Line: line, Reason: ReasonLineNotMatching})
		return
	}
	fields := make(map[string]string, len(d.Columns))
	for _, c := range d.Columns {
		for _, p := range c.Paths {
			if v, ok := values[p]; ok {
				fields[c.Name] = v
				break
			}
		}
	}
	t.addRow(d, line, fields)
}

// textLineRecords reads the lines of a file by a template, one Table each; the last line may have no end of line.
func textLineRecords(br *bufio.Reader, ds Dataset) func() (Table, error) {
	tpl := lineTemplateOf(ds)
	line := 0
	var stopped error
	return func() (Table, error) {
		for stopped == nil {
			text, err := br.ReadBytes('\n')
			line++
			stopped = err
			if len(bytes.TrimSpace(text)) > 0 {
				var t Table
				t.textLine(ds, tpl, line, text)
				return t, nil
			}
		}
		return Table{}, stopped
	}
}

func parseTextLines(d Dataset, data []byte, maxRows int) Table {
	var t Table
	tpl := lineTemplateOf(d)
	br := bufio.NewReader(bytes.NewReader(data))
	for line := 1; ; line++ {
		text, err := br.ReadBytes('\n')
		t.textLine(d, tpl, line, text)
		if err != nil || t.over(maxRows) {
			return t
		}
	}
}

// checkLineTemplate checks the line_template of a dataset against its parser: the lines parser has one that compiles, and the
// columns read the names of its places; any other parser has none.
func (d Dataset) checkLineTemplate(c *collector, at, where string) {
	if d.Parser != ParserLines {
		if d.LineTemplate != "" {
			c.add(ecSrcLineParser, at+ptr("line_template"), Params{"dataset": d.ID, "parser": d.Parser}, "%s: line_template belongs to the lines parser", where)
		}
		return
	}
	if d.LineTemplate == "" {
		c.add(ecSrcLineParser, at+ptr("line_template"), Params{"dataset": d.ID, "parser": d.Parser}, "%s: the lines parser needs a line_template, the shape of one line with places such as {name}", where)
		return
	}
	tpl, err := CompileLineTemplate(d.LineTemplate)
	if err != nil {
		c.add(ecSrcLineTemplate, at+ptr("line_template"), Params{"dataset": d.ID, "reason": err.Error()}, "%s: line_template is not valid: %s", where, err.Error())
		return
	}
	for i, col := range d.Columns {
		for j, p := range col.Paths {
			if !slices.Contains(tpl.names, p) {
				c.add(ecSrcLinePath, at+ptr("columns", i, "paths", j), Params{"dataset": d.ID, "name": col.Name, "path": p, "places": tpl.names},
					"%s: column %q reads %q, which is no place of the line_template (the places are %s)", where, clip(col.Name, idClipAt), clip(p, idClipAt), strings.Join(tpl.names, ", "))
			}
		}
	}
}
