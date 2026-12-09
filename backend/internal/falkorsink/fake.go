package falkorsink

import (
	"bufio"
	"errors"
	"net"
	"regexp"
	"sort"
	"strings"
	"sync"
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
		return f.login(args, authed), true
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
	return f.command(name, args), true
}

// login answers AUTH: the password, and the user when there is one.
func (f *Fake) login(args []string, authed *bool) string {
	pass, user := args[len(args)-1], ""
	if len(args) == 3 {
		user = args[1]
	}
	if pass != f.password || user != f.user {
		return "-WRONGPASS invalid username-password pair or user is disabled.\r\n"
	}
	*authed = true
	return "+OK\r\n"
}

// command answers a command of a connection that is logged in.
func (f *Fake) command(name string, args []string) string {
	switch name {
	case "PING":
		return "+PONG\r\n"
	case "GRAPH.LIST":
		return "*0\r\n"
	case "GRAPH.DELETE":
		if len(args) != 2 || f.graphs[args[1]] == nil {
			return "-ERR Invalid graph operation on empty key\r\n"
		}
		delete(f.graphs, args[1])
		return "+Graph removed, internal execution time: 0.1 milliseconds\r\n"
	case "GRAPH.QUERY":
		if len(args) != 3 {
			return "-ERR wrong number of arguments for 'graph.query' command\r\n"
		}
		if err := f.query(args[1], args[2]); err != nil {
			return "-ERR " + err.Error() + "\r\n"
		}
		return "*3\r\n*0\r\n*0\r\n*1\r\n$19\r\nCached execution: 0\r\n"
	}
	return "-ERR unknown command '" + args[0] + "'\r\n"
}

var (
	reIndex   = regexp.MustCompile("^CREATE INDEX FOR \\(n:`(\\w+)`\\) ON \\(n\\.praxium_id\\)$")
	reNodeSet = regexp.MustCompile("^UNWIND \\$rows AS r MERGE \\(n:`(\\w+)` \\{praxium_id: r\\.id\\}\\) SET n = r\\.props$")
	reNodeDel = regexp.MustCompile("^UNWIND \\$rows AS r MATCH \\(n:`(\\w+)` \\{praxium_id: r\\.id\\}\\) DETACH DELETE n$")
	reRelSet  = regexp.MustCompile("^UNWIND \\$rows AS r MATCH \\(a:`(\\w+)` \\{praxium_id: r\\.src\\}\\), \\(b:`(\\w+)` \\{praxium_id: r\\.dst\\}\\) MERGE \\(a\\)-\\[e:`(\\w+)` \\{praxium_id: r\\.id\\}\\]->\\(b\\) SET e = r\\.props$")
	reRelDel  = regexp.MustCompile("^UNWIND \\$rows AS r MATCH \\(a:`(\\w+)` \\{praxium_id: r\\.src\\}\\)-\\[e:`(\\w+)` \\{praxium_id: r\\.id\\}\\]->\\(b:`(\\w+)` \\{praxium_id: r\\.dst\\}\\) DELETE e$")
)

// fakeOps are the queries of the export the fake knows, each by the shape of its text.
var fakeOps = []struct {
	re  *regexp.Regexp
	run func(g *fakeGraph, m []string, rows []any) error
}{
	{reIndex, (*fakeGraph).index}, {reNodeSet, (*fakeGraph).setNodes}, {reNodeDel, (*fakeGraph).delNodes},
	{reRelSet, (*fakeGraph).setRels}, {reRelDel, (*fakeGraph).delRels},
}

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
	for _, op := range fakeOps {
		if m := op.re.FindStringSubmatch(query); m != nil {
			return op.run(g, m, rows)
		}
	}
	return errors.New("the fake FalkorDB does not know this query: " + query)
}

func rowAt(rows []any, i int) map[string]any { m, _ := rows[i].(map[string]any); return m }

func strOf(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func propsOf(m map[string]any) map[string]any { p, _ := m["props"].(map[string]any); return p }

func (g *fakeGraph) index(m []string, _ []any) error {
	if g.indexed[m[1]] {
		return errors.New("Attribute 'praxium_id' is already indexed")
	}
	g.indexed[m[1]] = true
	return nil
}

func (g *fakeGraph) setNodes(m []string, rows []any) error {
	for i := range rows {
		g.nodes[strOf(rowAt(rows, i), "id")] = FakeNode{Label: m[1], Props: propsOf(rowAt(rows, i))}
	}
	return nil
}

func (g *fakeGraph) delNodes(m []string, rows []any) error {
	for i := range rows {
		id := strOf(rowAt(rows, i), "id")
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

func (g *fakeGraph) setRels(m []string, rows []any) error {
	for i := range rows {
		r := rowAt(rows, i)
		a, b := g.nodes[strOf(r, "src")], g.nodes[strOf(r, "dst")]
		if a.Label == m[1] && b.Label == m[2] {
			g.rels[strOf(r, "id")] = FakeRel{Type: m[3], Src: strOf(r, "src"), Dst: strOf(r, "dst"), Props: propsOf(r)}
		}
	}
	return nil
}

func (g *fakeGraph) delRels(m []string, rows []any) error {
	for i := range rows {
		id := strOf(rowAt(rows, i), "id")
		if r, ok := g.rels[id]; ok && r.Type == m[2] {
			delete(g.rels, id)
		}
	}
	return nil
}
