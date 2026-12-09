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
	var re strings.Builder
	re.WriteString(`^`)
	t := &LineTemplate{}
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			re.WriteString(regexp.QuoteMeta(lit.String()))
			lit.Reset()
		}
	}
	prevPlace := false
	space := false
	for i := 0; i < len(text); i++ {
		ch := text[i]
		switch {
		case ch == ' ' || ch == '\t':
			if !space {
				flush()
				re.WriteString(`\s+`)
				space = true
			}
			prevPlace = false
			continue
		case ch == '{' && i+1 < len(text) && text[i+1] == '{':
			lit.WriteByte('{')
			i++
		case ch == '}' && i+1 < len(text) && text[i+1] == '}':
			lit.WriteByte('}')
			i++
		case ch == '{':
			end := strings.IndexByte(text[i:], '}')
			if end < 0 {
				return nil, &LineTemplateError{Reason: "a { has no } after it; write {{ for the character {", At: i}
			}
			if prevPlace && !space && lit.Len() == 0 {
				return nil, &LineTemplateError{Reason: "two places follow each other with nothing between them, so where the first ends is not known", At: i}
			}
			pat, name, err := linePlace(text[i+1:i+end], i)
			if err != nil {
				return nil, err
			}
			for _, n := range t.names {
				if n == name {
					return nil, &LineTemplateError{Reason: "the place " + name + " is written twice", At: i}
				}
			}
			if len(t.names) >= MaxLinePlaces {
				return nil, &LineTemplateError{Reason: "more than " + itoa(MaxLinePlaces) + " places", At: i}
			}
			flush()
			re.WriteString(pat)
			t.names = append(t.names, name)
			i += end
			prevPlace, space = true, false
			continue
		case ch == '}':
			return nil, &LineTemplateError{Reason: "a } with no { before it; write }} for the character }", At: i}
		default:
			lit.WriteByte(ch)
		}
		prevPlace, space = false, false
	}
	flush()
	if len(t.names) == 0 {
		return nil, &LineTemplateError{Reason: "the template has no place {name} to read a value into"}
	}
	re.WriteString(`$`)
	var err error
	if t.re, err = regexp.Compile(re.String()); err != nil {
		return nil, &LineTemplateError{Reason: "the template cannot be matched"}
	}
	return t, nil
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
