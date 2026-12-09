package falkorsink

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The check of a real server (praxium falkordb check). The tests of this unit run against the Fake, which only knows what was written down of
// the servers; this puts the same queries the export sends to a server, in a graph of its own that it makes and deletes, and says what the
// server did with them: the version, the permissions of the user, the index list, the types of numbers, the escapes of strings, lists, the
// same id twice in one batch, and the deletes. Nothing outside that graph is read or written.

// SupportedLines are the lines of FalkorDB this export is tried against ("4.22" is 4.22.x, the C engine that is kept up; "6.2" is 6.2.x, the
// Rust engine on Valkey). The table of the guide says the same.
var SupportedLines = []string{"4.22", "6.2"}

// The states of a step of the check.
const (
	StepOK   = "ok"
	StepFail = "FAIL"
	StepInfo = "info"
	StepSkip = "skip"
)

// CheckStep is one thing the check looked at and what it found.
type CheckStep struct {
	Name, Status, Detail string
}

// CheckReport is the steps of one check, in the order they ran.
type CheckReport struct{ Steps []CheckStep }

// Failed says whether a step failed.
func (r CheckReport) Failed() bool {
	return slices.ContainsFunc(r.Steps, func(s CheckStep) bool { return s.Status == StepFail })
}

func (r *CheckReport) add(name, status, detail string) {
	r.Steps = append(r.Steps, CheckStep{Name: name, Status: status, Detail: detail})
}

func (r *CheckReport) done(name string, err error, detail string) bool {
	if err != nil {
		r.add(name, StepFail, hintOf(err))
		return false
	}
	r.add(name, StepOK, detail)
	return true
}

// hintOf is the text of an error, with what to do about a permission that is missing. The error has the server's words with the password
// taken out (Do scrubs it).
func hintOf(err error) string {
	text := err.Error()
	if strings.Contains(text, "NOPERM") {
		text += " (the user may not run the command: see the ACL in the guide, section FalkorDB)"
	}
	return text
}

const (
	checkLabel  = "`CheckNode`"
	checkDup    = "`CheckDup`"
	checkChild  = "`CheckChild`"
	checkParent = "`CheckParent`"
	checkGrand  = "`CheckGrand`"
	checkLink   = "`CHECK_LINK`"
	checkText   = "줄\n따옴표\" 역슬래시\\ 제어\u0001 탭\t 😀"
)

// Check runs the check against the server of cfg; the name of the graph it makes gets its tag from bytes. It never returns an error: a failure
// is a step.
func Check(ctx context.Context, cfg Config, bytes kernel.ByteSource) CheckReport {
	var r CheckReport
	c, err := Dial(ctx, cfg)
	if !r.done("connect", err, "connected"+map[bool]string{true: " with TLS", false: ""}[cfg.TLS]) {
		return r
	}
	defer func() { _ = c.Close() }()
	checkVersion(ctx, c, &r)
	_, err = c.Do(ctx, "PING")
	r.done("ping", err, "PONG")
	graphs, err := c.Graphs(ctx)
	r.done("graph list", err, fmt.Sprintf("GRAPH.LIST answered (%d graphs)", len(graphs)))
	var tag [6]byte
	bytes.Fill(tag[:])
	name := "praxium_check_" + hex.EncodeToString(tag[:])
	defer func() { _ = c.DeleteGraph(context.WithoutCancel(ctx), name) }() // the graph of the check does not stay, whatever happens
	checkIndex(ctx, c, name, &r)
	checkValues(ctx, c, name, &r)
	checkLinks(ctx, c, name, &r)
	checkDelete(ctx, c, name, &r)
	return r
}

func checkVersion(ctx context.Context, c *Client, r *CheckReport) {
	product := serverProduct(ctx, c)
	module, line := graphModule(ctx, c)
	if line == "" {
		r.add("version", StepInfo, "server "+product+"; the module of the graphs did not say its version (MODULE LIST may be refused): check it by hand")
		return
	}
	if slices.Contains(SupportedLines, line) {
		r.add("version", StepOK, "server "+product+"; graph module "+module+", in the table of supported versions")
		return
	}
	r.add("version", StepInfo, "server "+product+"; graph module "+module+", not in the table of supported versions ("+strings.Join(SupportedLines, ", ")+"): it may work, this check says what it did")
}

// serverProduct is the server and its version from INFO, or "unknown".
func serverProduct(ctx context.Context, c *Client) string {
	product := "unknown"
	reply, err := c.Do(ctx, "INFO", "server")
	if err != nil {
		return product
	}
	text, _ := reply.(string)
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && (k == "valkey_version" || k == "redis_version") {
			product = strings.TrimSuffix(k, "_version") + " " + v
		}
	}
	return product
}

// graphModule is the version of the graph module from MODULE LIST, and its line (4.22, 6.2); both are "unknown" and empty when it is not said.
func graphModule(ctx context.Context, c *Client) (module, line string) {
	module = "unknown"
	reply, err := c.Do(ctx, "MODULE", "LIST")
	if err != nil {
		return module, ""
	}
	mods, _ := reply.([]any)
	for _, m := range mods {
		if v, ok := moduleVersion(m); ok {
			module, line = fmt.Sprintf("%d.%d.%d", v/10000, v/100%100, v%100), fmt.Sprintf("%d.%d", v/10000, v/100%100)
		}
	}
	return module, line
}

// moduleVersion reads one entry of MODULE LIST ([name, graph, ver, 42206, ...]).
func moduleVersion(entry any) (int, bool) {
	kv, _ := entry.([]any)
	var name string
	var ver int64
	for i := 0; i+1 < len(kv); i += 2 {
		switch kv[i] {
		case "name":
			name, _ = kv[i+1].(string)
		case "ver":
			ver, _ = kv[i+1].(int64)
		}
	}
	return int(ver), name == "graph" && ver > 0
}

func checkIndex(ctx context.Context, c *Client, graph string, r *CheckReport) {
	if !r.done("index create", c.Query(ctx, graph, indexQuery(checkLabel, propID), nil), "CREATE INDEX answered") {
		return
	}
	indexes, known, err := c.NodeIndexes(ctx, graph)
	switch {
	case err != nil:
		r.done("index list", err, "")
	case !known:
		r.add("index list", StepFail, "CALL db.indexes() answered in a shape this client does not read: the export cannot tell whether an index is there")
	case !indexes["CheckNode"][propID]:
		r.add("index list", StepFail, "the index that was just made is not in CALL db.indexes()")
	default:
		r.add("index list", StepOK, "the index is in CALL db.indexes() (the export reads this list, never the words of an error)")
	}
	if err := c.Query(ctx, graph, indexQuery(checkLabel, propID), nil); err != nil {
		r.add("index twice", StepInfo, "a second CREATE INDEX is refused: "+truncate(err.Error(), 160)+" (not used by the export)")
	} else {
		r.add("index twice", StepInfo, "a second CREATE INDEX is accepted")
	}
}

func checkValues(ctx context.Context, c *Client, graph string, r *CheckReport) {
	props := map[string]any{propID: "chk_a", "s": checkText, "f": float64(2), "i": int64(2), "neg": -0.5, "tiny": 1.5e-7, "big": 1e21,
		"l": []any{int64(1), int64(2)}, "sl": []any{"a", "b"}, "e": []any{}, "org.k": true}
	row := map[string]any{"id": "chk_a", "props": props}
	if !r.done("write node", c.Query(ctx, graph, nodeSetQuery(checkLabel), map[string]any{"rows": []any{row}}), "MERGE ... SET n = props answered") {
		return
	}
	reply, err := c.read(ctx, graph, "MATCH (n:"+checkLabel+" {"+propID+": $id}) RETURN n.`s`, n.`f`, n.`i`, n.`neg`, n.`tiny`, n.`big`, n.`l`, n.`sl`, n.`e`, n.`org.k`",
		map[string]any{"id": "chk_a"})
	if err != nil {
		r.done("read back", err, "")
		return
	}
	if !checkReadBack(r, reply) {
		return
	}
	row["props"] = map[string]any{propID: "chk_a", "s": "again"}
	r.done("merge again", c.Query(ctx, graph, nodeSetQuery(checkLabel), map[string]any{"rows": []any{row}}), "")
	n, err := c.count(ctx, graph, "MATCH (n:"+checkLabel+") RETURN count(n)")
	switch {
	case err != nil:
		r.done("merge twice", err, "")
	case n != 1:
		r.add("merge twice", StepFail, fmt.Sprintf("MERGE of the same id twice left %d nodes, not 1", n))
	default:
		r.add("merge twice", StepOK, "MERGE of the same id again changes the node and makes no second one")
	}
	checkAncestors(ctx, c, graph, r)
	checkRead(ctx, c, graph, r)
	dups := []any{map[string]any{"id": "d1", "props": map[string]any{propID: "d1", "v": int64(1)}}, map[string]any{"id": "d1", "props": map[string]any{propID: "d1", "v": int64(2)}}}
	if err := c.Query(ctx, graph, nodeSetQuery(checkDup), map[string]any{"rows": dups}); err != nil {
		r.add("same id in one batch", StepInfo, "refused: "+truncate(err.Error(), 160)+" (the export never sends one: it keeps the later row of an id)")
	} else if n, err := c.count(ctx, graph, "MATCH (n:"+checkDup+") RETURN count(n)"); err != nil {
		r.add("same id in one batch", StepInfo, "could not be counted: "+truncate(err.Error(), 160))
	} else {
		r.add("same id in one batch", StepInfo, fmt.Sprintf("the same id twice in one MERGE batch gave %d node(s) (the export never sends one: it keeps the later row of an id)", n))
	}
}

// checkAncestors writes a node with the labels of its ancestors (SET n:`A`:`B`), as the export does for a type that has a parent, and finds it
// by the label of the parent.
// checkReadBack compares the ten values that were written (see checkValues) with what the server read back; false when it did not pass.
func checkReadBack(r *CheckReport, reply any) bool {
	cells, ok := firstRow(reply)
	if !ok || len(cells) != 10 {
		r.add("read back", StepFail, "the answer to the read of the node is not the row of ten values that was asked for")
		return false
	}
	var bad []string
	want := func(label string, cell any, typ int64, ok func(any) bool) {
		if t, v := compactCell(cell); t != typ || !ok(v) {
			bad = append(bad, fmt.Sprintf("%s (type %d, value %v)", label, t, truncate(fmt.Sprint(v), 40)))
		}
	}
	isNum := func(x float64) func(any) bool {
		return func(v any) bool { f, err := strconv.ParseFloat(fmt.Sprint(v), 64); return err == nil && f == x }
	}
	want("string with escapes", cells[0], 2, func(v any) bool { return v == checkText })
	want("float written 2.0", cells[1], 5, isNum(2))
	want("integer written 2", cells[2], 3, func(v any) bool { return v == int64(2) })
	want("negative float", cells[3], 5, isNum(-0.5))
	want("float 1.5e-7", cells[4], 5, isNum(1.5e-7))
	want("float 1e21", cells[5], 5, isNum(1e21))
	want("list of integers", cells[6], 6, func(v any) bool { return listOf(v, 3, 2) })
	want("list of strings", cells[7], 6, func(v any) bool { return listOf(v, 2, 2) })
	want("empty list", cells[8], 6, func(v any) bool { return listOf(v, 0, 0) })
	want("property with a dot in its name", cells[9], 4, func(v any) bool { return v == "true" })
	if len(bad) > 0 {
		r.add("values", StepFail, "read back differently from what was written: "+strings.Join(bad, "; "))
		return false
	}
	r.add("values", StepOK, "a float written with a point is a float and an integer is an integer; strings, lists (also an empty one) and exponents read back as written")
	return true
}

func checkAncestors(ctx context.Context, c *Client, graph string, r *CheckReport) {
	row := map[string]any{"id": "chk_c", "props": map[string]any{propID: "chk_c"}}
	if err := c.Query(ctx, graph, nodeSetQuery(checkChild, checkParent, checkGrand), map[string]any{"rows": []any{row}}); err != nil {
		r.add("ancestor labels", StepFail, "the server refused SET n:`A`:`B` ("+hintOf(err)+"): a node cannot be found by the type of its parent")
		return
	}
	for _, label := range []string{checkChild, checkParent, checkGrand} {
		if n, err := c.count(ctx, graph, "MATCH (n:"+label+") RETURN count(n)"); err != nil || n != 1 {
			r.add("ancestor labels", StepFail, fmt.Sprintf("a node written with the labels of its ancestors is not found by %s once (count %d, error %v)", label, n, err))
			return
		}
	}
	r.add("ancestor labels", StepOK, "a node is found by its own label and by the labels of its ancestors")
}

// checkRead runs a read through GRAPH.RO_QUERY with a timeout and the compact form, as the query of a person does, decodes a node out of the
// answer, and asks the server to write through the same command, which it must refuse.
func checkRead(ctx context.Context, c *Client, graph string, r *CheckReport) {
	res, err := c.ReadQuery(ctx, graph, "MATCH (n:"+checkLabel+") RETURN n LIMIT 1", nil, 5, 5*time.Second)
	if err != nil {
		r.add("read only query", StepFail, "GRAPH.RO_QUERY with TIMEOUT and --compact failed ("+hintOf(err)+"): the Cypher query of Praxium cannot be used with this server or user")
		return
	}
	var node map[string]any
	if len(res.Rows) == 1 && len(res.Rows[0]) == 1 {
		node, _ = res.Rows[0][0].(map[string]any)
	}
	props, _ := node["properties"].(map[string]any)
	labels, _ := node["labels"].([]any)
	if node == nil || node["_type"] != "node" || !slices.Contains(labels, any(strings.Trim(checkLabel, "`"))) || props[propID] != "chk_a" {
		r.add("read only query", StepFail, fmt.Sprintf("a node read by GRAPH.RO_QUERY did not come back with its label and its properties (%v)", truncate(fmt.Sprint(res.Rows), 120)))
		return
	}
	r.add("read only query", StepOK, "GRAPH.RO_QUERY with TIMEOUT and --compact answered; a node came back with its label and its properties")
	if _, err := c.ReadQuery(ctx, graph, "CREATE (:`CheckWrite` {k: 1})", nil, 5, 5*time.Second); err == nil {
		if n, cerr := c.count(ctx, graph, "MATCH (n:`CheckWrite`) RETURN count(n)"); cerr != nil || n > 0 {
			r.add("read only refuses a write", StepFail, "GRAPH.RO_QUERY wrote a node: it is not read-only on this server, and the Cypher query of Praxium must not be offered")
			return
		}
		r.add("read only refuses a write", StepInfo, "GRAPH.RO_QUERY answered a write query and wrote nothing")
		return
	}
	r.add("read only refuses a write", StepOK, "GRAPH.RO_QUERY refuses a query that writes")
}

func checkLinks(ctx context.Context, c *Client, graph string, r *CheckReport) {
	b := map[string]any{"id": "chk_b", "props": map[string]any{propID: "chk_b"}}
	rel := map[string]any{"id": "chk_r", "src": "chk_a", "dst": "chk_b", "props": map[string]any{propID: "chk_r"}}
	if !r.done("write link", firstErr(
		c.Query(ctx, graph, nodeSetQuery(checkLabel), map[string]any{"rows": []any{b}}),
		c.Query(ctx, graph, relSetQuery(checkLabel, checkLabel, checkLink), map[string]any{"rows": []any{rel}})), "MATCH, MATCH, MERGE of a relationship answered") {
		return
	}
	linkCount := "MATCH (a:" + checkLabel + ")-[e:" + checkLink + "]->(b:" + checkLabel + ") RETURN count(e)"
	if n, err := c.count(ctx, graph, linkCount); err != nil || n != 1 {
		r.add("link made", StepFail, fmt.Sprintf("the relationship is not there once (count %d, error %v)", n, err))
		return
	}
	r.add("link made", StepOK, "the relationship is there")
	if !r.done("delete link", c.Query(ctx, graph, relDeleteQuery(checkLabel, checkLabel, checkLink), map[string]any{"rows": []any{rel}}), "DELETE e answered") {
		return
	}
	if n, err := c.count(ctx, graph, linkCount); err != nil || n != 0 {
		r.add("link gone", StepFail, fmt.Sprintf("the relationship is still there (count %d, error %v)", n, err))
	} else {
		r.add("link gone", StepOK, "the relationship is gone")
	}
	_ = c.Query(ctx, graph, relSetQuery(checkLabel, checkLabel, checkLink), map[string]any{"rows": []any{rel}})
	if !r.done("delete node", c.Query(ctx, graph, nodeDeleteQuery(checkLabel), map[string]any{"rows": []any{b}}), "DETACH DELETE n answered") {
		return
	}
	n, err := c.count(ctx, graph, "MATCH (n:"+checkLabel+") RETURN count(n)")
	m, err2 := c.count(ctx, graph, linkCount)
	if err != nil || err2 != nil || n != 1 || m != 0 {
		r.add("node gone", StepFail, fmt.Sprintf("after DETACH DELETE there are %d nodes and %d relationships, not 1 and 0", n, m))
	} else {
		r.add("node gone", StepOK, "the node and its relationship are gone, the other node stays")
	}
}

func checkDelete(ctx context.Context, c *Client, graph string, r *CheckReport) {
	if !r.done("delete graph", c.DeleteGraph(ctx, graph), "the graph of the check is deleted") {
		return
	}
	r.done("delete missing graph", c.DeleteGraph(ctx, graph), "deleting a graph that is not there is no error (decided by GRAPH.LIST, not by words)")
	names, err := c.Graphs(ctx)
	switch {
	case err != nil:
		r.done("graph list after", err, "")
	case slices.Contains(names, graph):
		r.add("graph list after", StepFail, "the graph of the check is still in GRAPH.LIST")
	default:
		r.add("graph list after", StepOK, "the graph of the check is not in GRAPH.LIST")
	}
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// read runs a read query in the compact form, whose values carry their types.
func (c *Client) read(ctx context.Context, graph, query string, params map[string]any) (any, error) {
	text, err := withParams(query, params)
	if err != nil {
		return nil, err
	}
	return c.Do(ctx, "GRAPH.QUERY", graph, text, "--compact")
}

// count runs a query that returns one integer.
func (c *Client) count(ctx context.Context, graph, query string) (int64, error) {
	reply, err := c.read(ctx, graph, query, nil)
	if err != nil {
		return 0, err
	}
	cells, ok := firstRow(reply)
	if !ok || len(cells) != 1 {
		return 0, kernel.Errorf(CodeProtocol, "the answer to a count is not one value")
	}
	t, v := compactCell(cells[0])
	n, ok := v.(int64)
	if t != 3 || !ok {
		return 0, kernel.Errorf(CodeProtocol, "the answer to a count is not an integer (type %d)", t)
	}
	return n, nil
}

// firstRow is the values of the first row of an answer ([header, rows, statistics]).
func firstRow(reply any) ([]any, bool) {
	parts, _ := reply.([]any)
	if len(parts) < 2 {
		return nil, false
	}
	rows, _ := parts[1].([]any)
	if len(rows) == 0 {
		return nil, false
	}
	row, ok := rows[0].([]any)
	return row, ok
}

// compactCell is the type and the value of a value of the compact form ([type, value]); a list's value is its cells.
func compactCell(cell any) (int64, any) {
	pair, _ := cell.([]any)
	if len(pair) != 2 {
		return 0, nil
	}
	t, _ := pair[0].(int64)
	return t, pair[1]
}

// listOf says whether a value is a list of n cells that are all of one type.
func listOf(v any, typ int64, n int) bool {
	cells, ok := v.([]any)
	if !ok || len(cells) != n {
		return false
	}
	for _, e := range cells {
		if t, _ := compactCell(e); t != typ {
			return false
		}
	}
	return true
}
