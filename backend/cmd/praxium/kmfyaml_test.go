package main

import (
	"fmt"
	"strings"
	"testing"
)

// The checks of deploy/kubernetes (kmfmanifest_test.go) read the manifests with this reader and not with a YAML library:
// the repository has none for Go, and a new dependency is not worth four checks. It reads the one form the manifests are
// written in: block mappings and lists (a list under a key may start at the key's own indent or deeper), scalars plain
// or in quotes, "[]" and "{}", a flow list of scalars, comments, and documents split by "---". It refuses everything
// else (anchors, aliases, block scalars, tags, flow maps with content, tabs in the indent) with the line number, so a
// manifest written another way fails a check loudly instead of being read wrongly.

const (
	kmfScalar = iota
	kmfMap
	kmfList
)

// kmfNode is one value: a scalar (its text, quotes taken off), a mapping (keys in the order written) or a list.
type kmfNode struct {
	kind  int
	text  string
	keys  []string
	items map[string]*kmfNode
	list  []*kmfNode
}

// kmfAt follows the keys; it gives nil where the path is not there.
func (n *kmfNode) kmfAt(path ...string) *kmfNode {
	cur := n
	for _, k := range path {
		if cur == nil || cur.kind != kmfMap {
			return nil
		}
		cur = cur.items[k]
	}
	return cur
}

// kmfStr is the text of the scalar at the path, "" where there is none.
func (n *kmfNode) kmfStr(path ...string) string {
	if v := n.kmfAt(path...); v != nil && v.kind == kmfScalar {
		return v.text
	}
	return ""
}

// kmfSeq is the elements of the list at the path, nil where there is none.
func (n *kmfNode) kmfSeq(path ...string) []*kmfNode {
	if v := n.kmfAt(path...); v != nil && v.kind == kmfList {
		return v.list
	}
	return nil
}

// kmfStrs is the texts of the scalar elements of the list at the path.
func (n *kmfNode) kmfStrs(path ...string) []string {
	var out []string
	for _, e := range n.kmfSeq(path...) {
		out = append(out, e.text)
	}
	return out
}

type kmfLine struct {
	no, indent int
	text       string
}

type kmfParser struct {
	lines []kmfLine
	pos   int
}

// kmfParseAll reads every document of a file.
func kmfParseAll(text string) ([]*kmfNode, error) {
	var docs []*kmfNode
	for _, part := range kmfSplitDocs(text) {
		lines, err := kmfLines(part.text, part.first)
		if err != nil {
			return nil, err
		}
		if len(lines) == 0 {
			continue
		}
		p := &kmfParser{lines: lines}
		n, err := p.kmfBlock(lines[0].indent)
		if err != nil {
			return nil, err
		}
		if p.pos != len(lines) {
			return nil, p.kmfErr("unexpected indentation")
		}
		docs = append(docs, n)
	}
	return docs, nil
}

type kmfPart struct {
	text  string
	first int
}

// kmfSplitDocs cuts the text at the lines that are "---".
func kmfSplitDocs(text string) []kmfPart {
	parts := []kmfPart{{first: 1}}
	for i, line := range strings.Split(text, "\n") {
		if strings.TrimRight(line, " \r") == "---" {
			parts = append(parts, kmfPart{first: i + 2})
			continue
		}
		last := &parts[len(parts)-1]
		last.text += line + "\n"
	}
	return parts
}

// kmfLines drops the comments and the empty lines and measures the indent of the rest.
func kmfLines(text string, first int) ([]kmfLine, error) {
	var out []kmfLine
	for i, raw := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimLeft(raw, " "), "\t") {
			return nil, fmt.Errorf("line %d: a tab in the indent", first+i)
		}
		body := strings.TrimRight(kmfStripComment(raw), " \r")
		trimmed := strings.TrimLeft(body, " ")
		if trimmed == "" {
			continue
		}
		out = append(out, kmfLine{no: first + i, indent: len(body) - len(trimmed), text: trimmed})
	}
	return out, nil
}

// kmfStripComment cuts a comment: a # at the start or after a space, outside quotes.
func kmfStripComment(s string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\'' && !inDouble:
			inSingle = !inSingle
		case c == '"' && !inSingle:
			inDouble = !inDouble
		case c == '#' && !inSingle && !inDouble && (i == 0 || s[i-1] == ' '):
			return s[:i]
		}
	}
	return s
}

func (p *kmfParser) kmfErr(msg string) error {
	at := p.pos
	if at >= len(p.lines) {
		at = len(p.lines) - 1
	}
	return fmt.Errorf("line %d: %s", p.lines[at].no, msg)
}

func kmfIsItem(t string) bool { return t == "-" || strings.HasPrefix(t, "- ") }

func (p *kmfParser) kmfBlock(indent int) (*kmfNode, error) {
	if kmfIsItem(p.lines[p.pos].text) {
		return p.kmfList(indent)
	}
	return p.kmfMapping(indent)
}

func (p *kmfParser) kmfMapping(indent int) (*kmfNode, error) {
	n := &kmfNode{kind: kmfMap, items: map[string]*kmfNode{}}
	for p.pos < len(p.lines) {
		ln := p.lines[p.pos]
		if ln.indent < indent || (ln.indent == indent && kmfIsItem(ln.text)) {
			break
		}
		if ln.indent > indent {
			return nil, p.kmfErr("unexpected indentation")
		}
		key, rest, ok := kmfSplitKey(ln.text)
		if !ok || strings.HasPrefix(key, "<<") {
			return nil, p.kmfErr("not a plain key: " + ln.text)
		}
		if _, dup := n.items[key]; dup {
			return nil, p.kmfErr("the key " + key + " is there twice")
		}
		p.pos++
		v, err := p.kmfValue(rest, indent)
		if err != nil {
			return nil, err
		}
		n.keys = append(n.keys, key)
		n.items[key] = v
	}
	return n, nil
}

// value is what follows a key: the text on its line, or the block under it (a list may start at the key's own indent).
func (p *kmfParser) kmfValue(rest string, indent int) (*kmfNode, error) {
	if rest != "" {
		return kmfInline(rest, p.lines[p.pos-1].no)
	}
	if p.pos < len(p.lines) {
		next := p.lines[p.pos]
		if next.indent > indent || (next.indent == indent && kmfIsItem(next.text)) {
			return p.kmfBlock(next.indent)
		}
	}
	return &kmfNode{kind: kmfScalar}, nil
}

func (p *kmfParser) kmfList(indent int) (*kmfNode, error) {
	n := &kmfNode{kind: kmfList}
	for p.pos < len(p.lines) {
		ln := p.lines[p.pos]
		if ln.indent != indent || !kmfIsItem(ln.text) {
			break
		}
		item := strings.TrimLeft(ln.text[1:], " ")
		var v *kmfNode
		var err error
		switch _, _, isKey := kmfSplitKey(item); {
		case item == "":
			p.pos++
			v, err = p.kmfNested(indent)
		case isKey:
			// "- key: value": the rest of the item lines up with the key, so the line is read as if it started there
			p.lines[p.pos] = kmfLine{no: ln.no, indent: indent + len(ln.text) - len(item), text: item}
			v, err = p.kmfMapping(p.lines[p.pos].indent)
		default:
			p.pos++
			v, err = kmfInline(item, ln.no)
		}
		if err != nil {
			return nil, err
		}
		n.list = append(n.list, v)
	}
	return n, nil
}

// nested is the block of a list item that has nothing on its own line.
func (p *kmfParser) kmfNested(indent int) (*kmfNode, error) {
	if p.pos < len(p.lines) && p.lines[p.pos].indent > indent {
		return p.kmfBlock(p.lines[p.pos].indent)
	}
	return &kmfNode{kind: kmfScalar}, nil
}

// kmfSplitKey cuts "key: rest" at the first colon that is followed by a space or the end.
func kmfSplitKey(t string) (key, rest string, ok bool) {
	if t == "" || strings.ContainsRune(`"'[{`, rune(t[0])) {
		return "", "", false
	}
	for i := 0; i < len(t); i++ {
		if t[i] == ':' && (i+1 == len(t) || t[i+1] == ' ') {
			return t[:i], strings.TrimSpace(t[i+1:]), true
		}
	}
	return "", "", false
}

// kmfInline reads a value that is on the line of its key or its dash.
func kmfInline(s string, no int) (*kmfNode, error) {
	switch {
	case s == "":
		return &kmfNode{kind: kmfScalar}, nil
	case s == "[]":
		return &kmfNode{kind: kmfList}, nil
	case s == "{}":
		return &kmfNode{kind: kmfMap, items: map[string]*kmfNode{}}, nil
	case strings.HasPrefix(s, "{"):
		return nil, fmt.Errorf("line %d: a flow mapping with content is not read: %s", no, s)
	case strings.HasPrefix(s, "["):
		return kmfFlowList(s, no)
	case strings.ContainsRune("|>&*!%@`", rune(s[0])):
		return nil, fmt.Errorf("line %d: %q starts a construct the reader does not know", no, s[:1])
	case s[0] == '"' || s[0] == '\'':
		if len(s) < 2 || s[len(s)-1] != s[0] || strings.ContainsRune(s, '\\') {
			return nil, fmt.Errorf("line %d: a quoted text the reader does not know: %s", no, s)
		}
		return &kmfNode{kind: kmfScalar, text: s[1 : len(s)-1]}, nil
	}
	return &kmfNode{kind: kmfScalar, text: s}, nil
}

func kmfFlowList(s string, no int) (*kmfNode, error) {
	if !strings.HasSuffix(s, "]") {
		return nil, fmt.Errorf("line %d: a flow list that does not end on its line: %s", no, s)
	}
	n := &kmfNode{kind: kmfList}
	for _, part := range strings.Split(s[1:len(s)-1], ",") {
		e, err := kmfInline(strings.TrimSpace(part), no)
		if err != nil {
			return nil, err
		}
		n.list = append(n.list, e)
	}
	return n, nil
}

func TestKmfReaderReadsTheForms(t *testing.T) {
	docs, err := kmfParseAll(`# a comment
kind: A
metadata:
  name: "one # not a comment"   # a comment
  empty: {}
list:
- x
- y: 1
  z: [a, "b"]
deeper:
  -
    k: v
  - plain
---
kind: B
`)
	if err != nil || len(docs) != 2 {
		t.Fatalf("two documents expected: %d %v", len(docs), err)
	}
	a := docs[0]
	if got := a.kmfStr("metadata", "name"); got != "one # not a comment" {
		t.Errorf("name = %q", got)
	}
	if got := a.kmfSeq("list"); len(got) != 2 || got[0].text != "x" || got[1].kmfStr("y") != "1" || strings.Join(got[1].kmfStrs("z"), ",") != "a,b" {
		t.Errorf("list = %+v", got)
	}
	deep := a.kmfSeq("deeper")
	if len(deep) != 2 || deep[0].kmfStr("k") != "v" || deep[1].text != "plain" {
		t.Errorf("deeper = %+v", deep)
	}
	if docs[1].kmfStr("kind") != "B" || a.kmfAt("nope", "x") != nil || a.kmfStr("kind", "x") != "" {
		t.Error("the second document or the absent paths are not read as expected")
	}
}

func TestKmfReaderRefusesWhatItDoesNotRead(t *testing.T) {
	for name, text := range map[string]string{
		"an anchor":         "a: &x 1\n",
		"an alias":          "a: *x\n",
		"a block scalar":    "a: |\n  text\n",
		"a flow mapping":    "a: {b: 1}\n",
		"a tab":             "a:\n\tb: 1\n",
		"a key twice":       "a: 1\na: 2\n",
		"a deeper line":     "a: 1\n  b: 2\n",
		"an open flow list": "a: [b,\n",
		"an escape":         `a: "b\n"` + "\n",
		"a merge key":       "<<: x\n",
		"a list in a list":  "a:\n  - - q\n    - w\n",
	} {
		if _, err := kmfParseAll(text); err == nil {
			t.Errorf("%s is read, but the reader must refuse it", name)
		}
	}
}
