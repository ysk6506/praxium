package falkorsink

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Runner is what the exporter writes through; Client is one.
type Runner interface {
	Query(ctx context.Context, graph, query string, params map[string]any) error
	DeleteGraph(ctx context.Context, graph string) error
	Close() error
}

var _ Runner = (*Client)(nil)

// Source is what the exporter reads of a KG: the storage port, without its writing half.
type Source interface {
	graph.Reader
	graph.Feed
}

// Line is the outcome of a try as one line of a run report.
func Line(o graph.ExportState) string {
	mode := "changes"
	if o.Full {
		mode = "whole"
	}
	if o.OK {
		return "falkordb: ok graph=" + o.Graph + " " + mode + " nodes=" + itoa(o.Nodes) + " relationships=" + itoa(o.Relations) + " removed=" + itoa(o.Removed)
	}
	return "falkordb: failed graph=" + o.Graph + " code=" + o.Code + " (the KG is applied; the next run catches the graph up)"
}

// Exporter copies KGs into graphs of one FalkorDB.
type Exporter struct {
	Source  Source
	Cursors graph.ExportKeeper
	// Dial opens a connection for one pass.
	Dial func(ctx context.Context) (Runner, error)
	// Registry is the model the rows are named by.
	Registry func() *model.Registry
	// Target names where the copy goes (the server); with the name of the graph it is the key of the cursors.
	Target string
	Clock  kernel.Clock
	// BatchSize is how many rows go in one query (0: 1000).
	BatchSize int

	mu    sync.Mutex
	locks map[graph.KGID]*sync.Mutex
}

// DefaultBatch is how many rows go in one query.
const DefaultBatch = 1000

func (e *Exporter) lockOf(kg graph.KGID) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.locks == nil {
		e.locks = map[graph.KGID]*sync.Mutex{}
	}
	if e.locks[kg] == nil {
		e.locks[kg] = &sync.Mutex{}
	}
	return e.locks[kg]
}

// Sync brings the graph to the KG as it is readable now: the changes after the change number the cursor keeps, or the whole KG when
// there is no cursor, when the KG was restored (its generation changed) or went back, or when full asks for it. The outcome is kept
// whether it went through or not, and a failure leaves the cursor where it was, so that the next try writes the same changes again:
// every write is a MERGE, so a repeated one changes nothing.
func (e *Exporter) Sync(ctx context.Context, kg graph.KG, graphName string, full bool) (graph.ExportState, error) {
	l := e.lockOf(kg.ID)
	l.Lock()
	defer l.Unlock()
	target := e.Target + "/" + graphName // a graph of another name is another copy
	prev, _, err := e.Cursors.ExportState(ctx, kg.ID, target)
	if err != nil {
		return graph.ExportState{Graph: graphName, Code: string(kernel.CodeOf(err))}, err
	}
	out, err := e.run(ctx, kg, graphName, prev, full)
	out.Graph, out.At = graphName, e.Clock.Now()
	if err != nil {
		out = graph.ExportState{Loaded: prev.Loaded, Generation: prev.Generation, Seq: prev.Seq, Graph: graphName, At: out.At, Code: string(kernel.CodeOf(err))}
	} else {
		out.OK = true
	}
	if kerr := e.Cursors.KeepExport(ctx, kg.ID, target, out); kerr != nil && err == nil {
		out.OK, out.Code, err = false, string(kernel.CodeOf(kerr)), kerr
	}
	return out, err
}

func (e *Exporter) run(ctx context.Context, kg graph.KG, graphName string, prev graph.ExportState, full bool) (graph.ExportState, error) {
	snap, err := e.Source.Snapshot(ctx, graph.ReadPoint{KG: kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		return graph.ExportState{}, err
	}
	info := snap.Info()
	cli, err := e.Dial(ctx)
	if err != nil {
		return graph.ExportState{}, err
	}
	defer func() { _ = cli.Close() }()
	size := e.BatchSize
	if size <= 0 {
		size = DefaultBatch
	}
	x := &pass{e: e, kg: kg, snap: snap, cli: cli, graph: graphName, shaper: newShaper(e.Registry()), size: size,
		types: map[string]int{}, indexed: map[string]bool{}, bufs: map[string]*buffer{}}
	out := graph.ExportState{Loaded: true, Generation: info.Generation, Seq: info.Seq}
	if full || !prev.Loaded || prev.Generation != info.Generation || prev.Seq <= 0 || prev.Seq > info.Seq {
		out.Full = true
		err = x.loadAll(ctx)
	} else {
		err = x.catchUp(ctx, prev.Seq, info)
	}
	out.Nodes, out.Relations, out.Removed = x.nodes, x.rels, x.removed
	return out, err
}

// pass is one run of the exporter over one KG.
type pass struct {
	e      *Exporter
	kg     graph.KG
	snap   graph.Snapshot
	old    graph.Snapshot
	cli    Runner
	graph  string
	shaper *shaper
	size   int
	// types is the type number of the objects seen, by id, so that a link finds the labels of its ends.
	types   map[string]int
	indexed map[string]bool
	bufs    map[string]*buffer

	nodes, rels, removed int64
}

// buffer holds the rows of one query until a batch is full.
type buffer struct {
	rows  []any
	count *int64
}

// add puts a row to the batch of a query, and sends the batch when it is full.
func (x *pass) add(ctx context.Context, query string, row map[string]any, count *int64) error {
	b := x.bufs[query]
	if b == nil {
		b = &buffer{count: count}
		x.bufs[query] = b
	}
	b.rows = append(b.rows, row)
	if len(b.rows) >= x.size {
		return x.send(ctx, query, b)
	}
	return nil
}

func (x *pass) send(ctx context.Context, query string, b *buffer) error {
	if len(b.rows) == 0 {
		return nil
	}
	if err := x.cli.Query(ctx, x.graph, query, map[string]any{"rows": b.rows}); err != nil {
		return err
	}
	*b.count += int64(len(b.rows))
	b.rows = b.rows[:0]
	return nil
}

// flush sends every batch that is not empty, in the order of the query text (so the order is the same each time).
func (x *pass) flush(ctx context.Context) error {
	queries := make([]string, 0, len(x.bufs))
	for q := range x.bufs {
		queries = append(queries, q)
	}
	sort.Strings(queries)
	for _, q := range queries {
		if err := x.send(ctx, q, x.bufs[q]); err != nil {
			return err
		}
	}
	return nil
}

// index makes the index of the ids of a label, once for each pass; an index that is there is no error.
func (x *pass) index(ctx context.Context, label string) error {
	if x.indexed[label] {
		return nil
	}
	err := x.cli.Query(ctx, x.graph, "CREATE INDEX FOR (n:"+label+") ON (n."+propID+")", nil)
	if err != nil && !strings.Contains(err.Error(), "already indexed") {
		return err
	}
	x.indexed[label] = true
	return nil
}

func (x *pass) putObject(ctx context.Context, row graph.ObjectRow) error {
	t, props, err := x.shaper.object(ctx, x.snap, row)
	if err != nil {
		return err
	}
	x.types[row.ID.String()] = row.TypeNo
	if err := x.index(ctx, t.label); err != nil {
		return err
	}
	return x.add(ctx, "UNWIND $rows AS r MERGE (n:"+t.label+" {"+propID+": r.id}) SET n = r.props",
		map[string]any{"id": row.ID.String(), "props": props}, &x.nodes)
}

// typeOf is the type number of the object of an id in a snapshot, or false when it is not there.
func (x *pass) typeOf(ctx context.Context, snap graph.Snapshot, current bool, id graph.ObjectID) (int, bool, error) {
	if no, ok := x.types[id.String()]; ok && current {
		return no, true, nil
	}
	row, ok, err := snap.Object(ctx, id)
	if err != nil || !ok {
		return 0, false, err
	}
	if current {
		x.types[id.String()] = row.TypeNo
	}
	return row.TypeNo, true, nil
}

// ends is the labels of the two ends of a link in a snapshot, or false when an end is not there.
func (x *pass) ends(ctx context.Context, snap graph.Snapshot, current bool, row graph.LinkRow) (string, string, bool, error) {
	var labels [2]string
	for i, id := range []graph.ObjectID{row.Src, row.Dst} {
		no, ok, err := x.typeOf(ctx, snap, current, id)
		if err != nil || !ok {
			return "", "", false, err
		}
		t, err := x.shaper.typeOf(no)
		if err != nil {
			return "", "", false, err
		}
		labels[i] = t.label
	}
	return labels[0], labels[1], true, nil
}

func (x *pass) putLink(ctx context.Context, row graph.LinkRow) error {
	a, b, ok, err := x.ends(ctx, x.snap, true, row)
	if err != nil || !ok {
		return err
	}
	label, props, err := x.shaper.link(row)
	if err != nil {
		return err
	}
	return x.add(ctx, "UNWIND $rows AS r MATCH (a:"+a+" {"+propID+": r.src}), (b:"+b+" {"+propID+": r.dst}) MERGE (a)-[e:"+label+" {"+propID+": r.id}]->(b) SET e = r.props",
		map[string]any{"id": row.ID.String(), "src": row.Src.String(), "dst": row.Dst.String(), "props": props}, &x.rels)
}

// loadAll makes the graph again from the KG: it deletes the graph, then writes every node, then every relationship.
func (x *pass) loadAll(ctx context.Context) error {
	if err := x.cli.DeleteGraph(ctx, x.graph); err != nil {
		return err
	}
	var after graph.ObjectID
	for {
		rows, err := x.snap.ScanObjects(ctx, after, x.size)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := x.putObject(ctx, r); err != nil {
				return err
			}
		}
		if len(rows) < x.size {
			break
		}
		after = rows[len(rows)-1].ID
	}
	if err := x.flush(ctx); err != nil {
		return err
	}
	var afterLink graph.LinkID
	for {
		rows, err := x.snap.ScanLinks(ctx, afterLink, x.size)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := x.putLink(ctx, r); err != nil {
				return err
			}
		}
		if len(rows) < x.size {
			break
		}
		afterLink = rows[len(rows)-1].ID
	}
	return x.flush(ctx)
}

// touched is what the changes after a change number name: the objects and links whose state may differ from what the graph has.
type touched struct{ objects, links map[string]bool }

func (x *pass) touchedAfter(ctx context.Context, after int64, info graph.SnapshotInfo) (touched, error) {
	t := touched{objects: map[string]bool{}, links: map[string]bool{}}
	from := after
	for {
		page, err := x.e.Source.AppliedChanges(ctx, x.kg.ID, from, 100)
		if err != nil {
			return t, err
		}
		past := false
		for _, c := range page {
			from = max(from, c.Batch.Seq)
			if c.Batch.Seq > info.Seq {
				past = true // not readable in the snapshot: the next copy has it
				continue
			}
			for _, en := range c.Entries {
				switch en.Entity {
				case "object":
					t.objects[en.ID] = true
				case "link":
					t.links[en.ID] = true
				}
			}
		}
		if len(page) < 100 || past {
			break
		}
	}
	const lightPage = 10000
	from = after
	for {
		page, err := x.e.Source.LightChanges(ctx, x.kg.ID, from, lightPage)
		if err != nil {
			return t, err
		}
		for _, l := range page {
			if l.Seq <= info.Seq {
				t.objects[l.Object.String()] = true
			}
		}
		if len(page) < lightPage {
			break
		}
		next := page[len(page)-1].Seq - 1 // lines of the last change number may go on in the next page
		if next <= from {
			next = page[len(page)-1].Seq
		}
		from = next
	}
	return t, nil
}

// catchUp writes what changed after a change number: the nodes first, then the removals, then the relationships.
func (x *pass) catchUp(ctx context.Context, after int64, info graph.SnapshotInfo) error {
	t, err := x.touchedAfter(ctx, after, info)
	if err != nil {
		return err
	}
	if len(t.objects)+len(t.links) == 0 {
		return nil
	}
	old, err := x.e.Source.Snapshot(ctx, graph.ReadPoint{KG: x.kg.ID, Generation: info.Generation, Kind: graph.ReadSeq, Seq: after})
	if err != nil {
		return err
	}
	x.old = old
	var gone []graph.ObjectID
	for _, id := range sortedKeys(t.objects) {
		oid, err := kernel.ParseID[graph.ObjectKind](id)
		if err != nil {
			return err
		}
		row, ok, err := x.snap.Object(ctx, oid)
		if err != nil {
			return err
		}
		if ok {
			err = x.putObject(ctx, row)
		} else {
			gone = append(gone, oid)
		}
		if err != nil {
			return err
		}
	}
	if err := x.flush(ctx); err != nil {
		return err
	}
	var present []graph.LinkRow
	for _, id := range sortedKeys(t.links) {
		lid, err := kernel.ParseID[graph.LinkKind](id)
		if err != nil {
			return err
		}
		row, ok, err := x.snap.Link(ctx, lid)
		if err != nil {
			return err
		}
		if ok {
			present = append(present, row)
		} else if err := x.dropLink(ctx, lid); err != nil {
			return err
		}
	}
	for _, oid := range gone {
		if err := x.dropObject(ctx, oid); err != nil {
			return err
		}
	}
	if err := x.flush(ctx); err != nil {
		return err
	}
	for _, row := range present {
		if err := x.putLink(ctx, row); err != nil {
			return err
		}
	}
	return x.flush(ctx)
}

// dropObject deletes the node of an object that is not in the KG now, with its relationships. The label comes from the state the graph
// had: an object that was not in it (made and retired between two copies) was never written and needs no delete.
func (x *pass) dropObject(ctx context.Context, id graph.ObjectID) error {
	no, ok, err := x.typeOf(ctx, x.old, false, id)
	if err != nil || !ok {
		return err
	}
	t, err := x.shaper.typeOf(no)
	if err != nil {
		return err
	}
	return x.add(ctx, "UNWIND $rows AS r MATCH (n:"+t.label+" {"+propID+": r.id}) DETACH DELETE n", map[string]any{"id": id.String()}, &x.removed)
}

// dropLink deletes the relationship of a link that is not in the KG now.
func (x *pass) dropLink(ctx context.Context, id graph.LinkID) error {
	row, ok, err := x.old.Link(ctx, id)
	if err != nil || !ok {
		return err
	}
	a, b, ok, err := x.ends(ctx, x.old, false, row)
	if err != nil || !ok {
		return err
	}
	label, _, err := x.shaper.link(row)
	if err != nil {
		return err
	}
	return x.add(ctx, "UNWIND $rows AS r MATCH (a:"+a+" {"+propID+": r.src})-[e:"+label+" {"+propID+": r.id}]->(b:"+b+" {"+propID+": r.dst}) DELETE e",
		map[string]any{"id": id.String(), "src": row.Src.String(), "dst": row.Dst.String()}, &x.removed)
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
