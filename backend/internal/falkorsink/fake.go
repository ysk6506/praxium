package falkorsink

import (
	"bufio"
	"errors"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Fake is a FalkorDB for tests: a RESP server on the loopback that knows the handful of commands and the fixed shapes of the queries
// this unit writes, and keeps the graphs they make in memory. A query of another shape is an error, so a change of the shapes shows in the
// tests that use it. It is production code of this unit, not a test file, so that the tests of the composition root use it too.
type Fake struct {
	ln       net.Listener
	mu       sync.Mutex
	user     string
	password string
	fault    func(args []string) string
	graphs   map[string]*fakeGraph
	log      []string
	conns    []net.Conn
	wg       sync.WaitGroup
}

// FakeNode is a node of a graph of the Fake.
type FakeNode struct {
	Label string
	Props map[string]any
}

// FakeRel is a relationship of a graph of the Fake.
type FakeRel struct {
	Type, Src, Dst string
	Props          map[string]any
}

type fakeGraph struct {
	nodes   map[string]FakeNode // by id
	rels    map[string]FakeRel  // by id
	indexed map[string]bool
}

// Cleaner is what NewFake needs of a test.
type Cleaner interface {
	Helper()
	Cleanup(func())
	Fatalf(format string, args ...any)
}

// NewFake starts a Fake on a free loopback port; it stops with the test. A password (and a user, optionally) makes it ask for AUTH.
func NewFake(t Cleaner, user, password string) *Fake {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("the fake FalkorDB cannot listen: %v", err)
	}
	f := &Fake{ln: ln, user: user, password: password, graphs: map[string]*fakeGraph{}}
	f.wg.Add(1)
	go f.accept()
	t.Cleanup(func() {
		_ = ln.Close()
		f.mu.Lock()
		for _, c := range f.conns {
			_ = c.Close()
		}
		f.mu.Unlock()
		f.wg.Wait()
	})
	return f
}

// Addr is the address to connect to.
func (f *Fake) Addr() string { return f.ln.Addr().String() }

// SetFault makes the Fake answer the commands the function gives a text for with an error reply; nil takes it away.
func (f *Fake) SetFault(fn func(args []string) string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fault = fn
}

// Log is every command received, as one text each (the arguments of AUTH are left out).
func (f *Fake) Log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.log...)
}

// Nodes is the nodes of a graph by id.
func (f *Fake) Nodes(graph string) map[string]FakeNode {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]FakeNode{}
	if g := f.graphs[graph]; g != nil {
		for k, v := range g.nodes {
			out[k] = v
		}
	}
	return out
}

// Rels is the relationships of a graph by id.
func (f *Fake) Rels(graph string) map[string]FakeRel {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]FakeRel{}
	if g := f.graphs[graph]; g != nil {
		for k, v := range g.rels {
			out[k] = v
		}
	}
	return out
}

// Graphs is the names of the graphs there are.
func (f *Fake) Graphs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.graphs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (f *Fake) accept() {
	defer f.wg.Done()
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns = append(f.conns, c)
		f.mu.Unlock()
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			defer func() { _ = c.Close() }()
			f.serve(c)
		}()
	}
}

func (f *Fake) serve(c net.Conn) {
	r := bufio.NewReader(c)
	authed := f.password == ""
	for {
		args, err := readCommand(r)
		if err != nil {
			return
		}
		reply, ok := f.handle(args, &authed)
		if _, err := c.Write([]byte(reply)); err != nil || !ok {
			return
		}
	}
}

func readCommand(r *bufio.Reader) ([]string, error) {
	budget := maxReplyBytes
	v, err := readValue(r, 0, &budget)
	if err != nil {
		return nil, err
	}
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return nil, errors.New("not a command")
	}
	args := make([]string, len(list))
	for i, a := range list {
		s, ok := a.(string)
		if !ok {
			return nil, errors.New("not a command")
		}
		args[i] = s
	}
	return args, nil
}

func (f *Fake) handle(args []string, authed *bool) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := strings.ToUpper(args[0])
	if name == "AUTH" {
		f.log = append(f.log, "AUTH")
		pass, user := args[len(args)-1], ""
		if len(args) == 3 {
			user = args[1]
		}
		if pass != f.password || user != f.user {
			return "-WRONGPASS invalid username-password pair or user is disabled.\r\n", true
		}
		*authed = true
		return "+OK\r\n", true
	}
	f.log = append(f.log, strings.Join(args, " "))
	if !*authed {
		return "-NOAUTH Authentication required.\r\n", true
	}
	if f.fault != nil {
		if text := f.fault(args); text != "" {
			return "-" + text + "\r\n", true
		}
	}
	switch name {
	case "PING":
		return "+PONG\r\n", true
	case "GRAPH.LIST":
		return "*0\r\n", true
	case "GRAPH.DELETE":
		if len(args) != 2 || f.graphs[args[1]] == nil {
			return "-ERR Invalid graph operation on empty key\r\n", true
		}
		delete(f.graphs, args[1])
		return "+Graph removed, internal execution time: 0.1 milliseconds\r\n", true
	case "GRAPH.QUERY":
		if len(args) != 3 {
			return "-ERR wrong number of arguments for 'graph.query' command\r\n", true
		}
		if err := f.query(args[1], args[2]); err != nil {
			return "-ERR " + err.Error() + "\r\n", true
		}
		return "*3\r\n*0\r\n*0\r\n*1\r\n$19\r\nCached execution: 0\r\n", true
	}
	return "-ERR unknown command '" + args[0] + "'\r\n", true
}

var (
	reIndex   = regexp.MustCompile("^CREATE INDEX FOR \\(n:`(\\w+)`\\) ON \\(n\\.praxium_id\\)$")
	reNodeSet = regexp.MustCompile("^UNWIND \\$rows AS r MERGE \\(n:`(\\w+)` \\{praxium_id: r\\.id\\}\\) SET n = r\\.props$")
	reNodeDel = regexp.MustCompile("^UNWIND \\$rows AS r MATCH \\(n:`(\\w+)` \\{praxium_id: r\\.id\\}\\) DETACH DELETE n$")
	reRelSet  = regexp.MustCompile("^UNWIND \\$rows AS r MATCH \\(a:`(\\w+)` \\{praxium_id: r\\.src\\}\\), \\(b:`(\\w+)` \\{praxium_id: r\\.dst\\}\\) MERGE \\(a\\)-\\[e:`(\\w+)` \\{praxium_id: r\\.id\\}\\]->\\(b\\) SET e = r\\.props$")
	reRelDel  = regexp.MustCompile("^UNWIND \\$rows AS r MATCH \\(a:`(\\w+)` \\{praxium_id: r\\.src\\}\\)-\\[e:`(\\w+)` \\{praxium_id: r\\.id\\}\\]->\\(b:`(\\w+)` \\{praxium_id: r\\.dst\\}\\) DELETE e$")
)

func (f *Fake) query(name, text string) error {
	g := f.graphs[name]
	if g == nil {
		g = &fakeGraph{nodes: map[string]FakeNode{}, rels: map[string]FakeRel{}, indexed: map[string]bool{}}
		f.graphs[name] = g
	}
	params, query, err := parseParams(text)
	if err != nil {
		return errors.New("Failed to parse the parameters: " + err.Error())
	}
	rows, _ := params["rows"].([]any)
	row := func(i int) map[string]any { m, _ := rows[i].(map[string]any); return m }
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	props := func(m map[string]any) map[string]any { p, _ := m["props"].(map[string]any); return p }
	if m := reIndex.FindStringSubmatch(query); m != nil {
		if g.indexed[m[1]] {
			return errors.New("Attribute 'praxium_id' is already indexed")
		}
		g.indexed[m[1]] = true
		return nil
	}
	if m := reNodeSet.FindStringSubmatch(query); m != nil {
		for i := range rows {
			g.nodes[str(row(i), "id")] = FakeNode{Label: m[1], Props: props(row(i))}
		}
		return nil
	}
	if m := reNodeDel.FindStringSubmatch(query); m != nil {
		for i := range rows {
			id := str(row(i), "id")
			if n, ok := g.nodes[id]; ok && n.Label == m[1] {
				delete(g.nodes, id)
				for rid, r := range g.rels {
					if r.Src == id || r.Dst == id {
						delete(g.rels, rid)
					}
				}
			}
		}
		return nil
	}
	if m := reRelSet.FindStringSubmatch(query); m != nil {
		for i := range rows {
			r := row(i)
			a, b := g.nodes[str(r, "src")], g.nodes[str(r, "dst")]
			if a.Label == m[1] && b.Label == m[2] {
				g.rels[str(r, "id")] = FakeRel{Type: m[3], Src: str(r, "src"), Dst: str(r, "dst"), Props: props(r)}
			}
		}
		return nil
	}
	if m := reRelDel.FindStringSubmatch(query); m != nil {
		for i := range rows {
			id := str(row(i), "id")
			if r, ok := g.rels[id]; ok && r.Type == m[2] {
				delete(g.rels, id)
			}
		}
		return nil
	}
	return errors.New("the fake FalkorDB does not know this query: " + query)
}

// parseParams reads the "CYPHER name=literal ... " that starts a query, and gives the parameters and the rest.
func parseParams(text string) (map[string]any, string, error) {
	params := map[string]any{}
	rest, ok := strings.CutPrefix(text, "CYPHER ")
	if !ok {
		return params, text, nil
	}
	p := &litParser{s: rest}
	for {
		start := p.i
		name := p.ident()
		if name == "" || p.peek() != '=' {
			return params, rest[start:], nil
		}
		p.i++
		v, err := p.value()
		if err != nil {
			return nil, "", err
		}
		params[name] = v
		for p.peek() == ' ' {
			p.i++
		}
	}
}

type litParser struct {
	s string
	i int
}

func (p *litParser) peek() byte {
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}

func (p *litParser) ident() string {
	start := p.i
	for p.i < len(p.s) && (p.s[p.i] == '_' || p.s[p.i] >= 'a' && p.s[p.i] <= 'z' || p.s[p.i] >= 'A' && p.s[p.i] <= 'Z' || p.s[p.i] >= '0' && p.s[p.i] <= '9') {
		p.i++
	}
	return p.s[start:p.i]
}

func (p *litParser) value() (any, error) {
	switch c := p.peek(); {
	case c == '"':
		return p.str()
	case c == '[':
		p.i++
		out := []any{}
		for p.peek() != ']' {
			v, err := p.value()
			if err != nil {
				return nil, err
			}
			out = append(out, v)
			if p.peek() == ',' {
				p.i++
			}
		}
		p.i++
		return out, nil
	case c == '{':
		p.i++
		out := map[string]any{}
		for p.peek() != '}' {
			if p.peek() != '`' {
				return nil, errors.New("a key of a map is not in backticks")
			}
			end := strings.IndexByte(p.s[p.i+1:], '`')
			if end < 0 {
				return nil, errors.New("a key of a map is not closed")
			}
			key := p.s[p.i+1 : p.i+1+end]
			p.i += end + 2
			if p.peek() != ':' {
				return nil, errors.New("a key of a map has no value")
			}
			p.i++
			v, err := p.value()
			if err != nil {
				return nil, err
			}
			out[key] = v
			if p.peek() == ',' {
				p.i++
			}
		}
		p.i++
		return out, nil
	}
	start := p.i
	for p.i < len(p.s) && strings.IndexByte(",]} ", p.s[p.i]) < 0 {
		p.i++
	}
	switch w := p.s[start:p.i]; w {
	case "null":
		return nil, nil
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		if n, err := strconv.ParseInt(w, 10, 64); err == nil {
			return n, nil
		}
		if x, err := strconv.ParseFloat(w, 64); err == nil {
			return x, nil
		}
		return nil, errors.New("not a literal: " + w)
	}
}

func (p *litParser) str() (string, error) {
	p.i++
	var b strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch {
		case c == '"':
			p.i++
			return b.String(), nil
		case c == '\\' && p.i+1 < len(p.s):
			p.i++
			switch e := p.s[p.i]; e {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				n, err := strconv.ParseUint(p.s[p.i+1:min(p.i+5, len(p.s))], 16, 32)
				if err != nil {
					return "", errors.New("a bad \\u escape")
				}
				b.WriteRune(rune(n))
				p.i += 4
			default:
				b.WriteByte(e)
			}
			p.i++
		default:
			r, n := utf8.DecodeRuneInString(p.s[p.i:])
			b.WriteRune(r)
			p.i += n
		}
	}
	return "", errors.New("a string is not closed")
}
