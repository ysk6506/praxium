package ingest

import (
	"context"
	"strings"
	"testing"
)

func lnsDataset(tpl string, cols ...string) Dataset {
	d := Dataset{ID: "log", Parser: ParserLines, LineTemplate: tpl, NaturalKey: []string{cols[0]}}
	for _, c := range cols {
		d.Columns = append(d.Columns, Column{Name: c, Paths: []string{c}})
	}
	return d
}

// [REQ-228] A text file that is not a table is read by the shape of one line: places for the values, a space for a run of white
// space, a blank line passed over and a line of another shape reported as unreadable (and counted).
func TestLnsTemplateReadsALogLine(t *testing.T) {
	d := lnsDataset("{at:word} [{level}] {host:word} {ms:number}ms {msg}", "at", "level", "host", "ms", "msg")
	data := "2026-01-02T03:04:05Z [WARN] host-1.example.test 12.5ms disk   is almost full\n" +
		"\n" +
		"not a log line\r\n" +
		"2026-01-02T03:04:06Z [INFO] host-2.example.test 7ms ok"
	tab := Parse(d, []byte(data))
	if len(tab.Rows) != 2 || len(tab.Unreadable) != 1 {
		t.Fatalf("rows=%d unreadable=%d", len(tab.Rows), len(tab.Unreadable))
	}
	r := tab.Rows[0]
	if r.Fields["level"] != "WARN" || r.Fields["host"] != "host-1.example.test" || r.Fields["ms"] != "12.5" || r.Fields["msg"] != "disk   is almost full" || r.Line != 1 {
		t.Fatalf("row %+v", r)
	}
	if u := tab.Unreadable[0]; u.Line != 3 || u.Reason != ReasonLineNotMatching {
		t.Fatalf("unreadable %+v", u)
	}
	if tab.Rows[1].Line != 4 || tab.Rows[1].Fields["ms"] != "7" {
		t.Fatalf("last line without an end of line: %+v", tab.Rows[1])
	}
}

// [REQ-228] Reading page by page gives the rows and the unreadable lines that reading the whole file gives.
func TestLnsStreamGivesTheSameRowsAsParse(t *testing.T) {
	d := lnsDataset("{id:word}  =  {value}", "id", "value")
	data := "a = 1\nb   =   two words\nbroken\n\nc = 3\n"
	var rows, bad int
	for p, err := range StreamPages(context.Background(), strings.NewReader(data), d, PageOptions{MaxRows: 2}) {
		if err != nil {
			t.Fatal(err)
		}
		rows += len(p.Rows)
		bad += len(p.Unreadable)
		if p.Last && !p.End.Complete {
			t.Fatalf("end %+v", p.End)
		}
	}
	tab := Parse(d, []byte(data))
	if rows != 3 || bad != 1 || len(tab.Rows) != rows || len(tab.Unreadable) != bad {
		t.Fatalf("stream %d/%d parse %d/%d", rows, bad, len(tab.Rows), len(tab.Unreadable))
	}
}

// [REQ-228] A template that is empty, too long, has no place, repeats a name or has an unclosed brace is refused, and the checks of a definition name the place.
func TestLnsTemplateIsCheckedAtDefinition(t *testing.T) {
	for _, bad := range []string{"", "{a", "a}", "{a}{b}", "{a} {a}", "{1a}", "{a:date}", "no places", "{x:}"} {
		if _, err := CompileLineTemplate(bad); err == nil {
			t.Errorf("template %q compiled", bad)
		}
	}
	tpl, err := CompileLineTemplate("{{literal}} {a:number} {b:word}")
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := tpl.Match([]byte("{literal} -3,5 x")); !ok || m["a"] != "-3,5" || m["b"] != "x" {
		t.Fatalf("match %v %v", m, ok)
	}
	if _, ok := tpl.Match([]byte("{literal} abc x")); ok {
		t.Fatal("a number place matched text")
	}
	if _, err := CompileLineTemplate(strings.Repeat("{a}x", 0) + strings.Repeat("a", MaxLineTemplate+1) + "{a}"); err == nil {
		t.Fatal("a template over the length limit compiled")
	}
}
