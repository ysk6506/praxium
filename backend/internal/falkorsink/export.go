package falkorsink

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Runner is what the exporter writes through; Client is one.
type Runner interface {
	Query(ctx context.Context, graph, query string, params map[string]any) error
	DeleteGraph(ctx context.Context, graph string) error
	// NodeIndexes is the properties that have an index, for each label; known is false when the list of indexes could not be read.
	NodeIndexes(ctx context.Context, graph string) (indexes map[string]map[string]bool, known bool, err error)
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
	// MaxSensitivity is the highest sensitivity of a property that goes into the graph (empty: open, the lowest). The graph has no access
	// control of the KG's, so what is above it is not copied (ADR-0207).
	MaxSensitivity model.Sensitivity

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
	x := &pass{e: e, kg: kg, snap: snap, cli: cli, graph: graphName, shaper: newShaperAt(e.Registry(), e.MaxSensitivity), size: size,
		types: map[string]int{}, indexed: map[string]bool{}, bufs: map[string]*buffer{}}
	out := graph.ExportState{Loaded: true, Generation: info.Generation, Seq: info.Seq}
	if full || !prev.Loaded || prev.Generation != info.Generation || prev.Seq <= 0 || prev.Seq > info.Seq {
		out.Full = true
		err = x.loadAll(ctx)
	} else {
		err = x.catchUp(ctx, prev.Seq, info)
	}
	if err == nil && (out.Full || info.Seq != prev.Seq) {
		err = x.writeMeta(ctx, info) // last: a graph whose meta node says a change number holds everything up to it
	}
	out.Nodes, out.Relations, out.Removed = x.nodes, x.rels, x.removed
	return out, err
}

// writeMeta writes the meta node of the graph: which KG it copies, up to which change and which sealed version, the version of the shape of
// the graph, the highest sensitivity it holds and when it was written. Its praxium_id is the id of the KG.
func (x *pass) writeMeta(ctx context.Context, info graph.SnapshotInfo) error {
	version := ""
	vs, err := x.e.Source.Versions(ctx, x.kg.ID)
	if err != nil {
		return err
	}
	var best int64 = -1
	for _, v := range vs {
		if v.Generation == info.Generation && v.SealedSeq <= info.Seq && v.SealedSeq > best {
			best, version = v.SealedSeq, v.ID.String()
		}
	}
	row := map[string]any{"id": x.kg.ID.String(), "props": map[string]any{
		propID: x.kg.ID.String(), "kg": x.kg.Name, "kg_version_id": version, "applied_seq": info.Seq, "generation": int64(info.Generation),
		"schema_version": int64(SchemaVersion), "max_sensitivity": string(x.shaper.max), "loaded_at": x.e.Clock.Now().UTC().Format(time.RFC3339),
	}}
	return x.cli.Query(ctx, x.graph, nodeSetQuery("`"+MetaLabel+"`"), map[string]any{"rows": []any{row}})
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
	// indexes is the labels the server says have the index of the ids; read once, when the first index is wanted. when the list could not be read
	// an index is made and an error of it is an error.
	indexes map[string]map[string]bool
	listed  bool
	bufs    map[string]*buffer

	nodes, rels, removed int64
}

// buffer holds the rows of one query until a batch is full. A row is kept once for each id: the same id twice in one query is one row, the
// later one (the writes would have run in this order, and the later wins), for servers do not agree on what a MERGE does with the same
// key twice in one batch (it may make two nodes).
type buffer struct {
	rows  []any
	at    map[string]int
	count *int64
}

// add puts a row to the batch of a query, and sends the batch when it is full.
func (x *pass) add(ctx context.Context, query string, row map[string]any, count *int64) error {
	b := x.bufs[query]
	if b == nil {
		b = &buffer{count: count}
		x.bufs[query] = b
	}
	if id, ok := row["id"].(string); ok {
		if i, dup := b.at[id]; dup {
			b.rows[i] = row
			return nil
		}
		if b.at == nil {
			b.at = map[string]int{}
		}
		b.at[id] = len(b.rows)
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
	b.rows, b.at = b.rows[:0], nil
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

// index makes the index of a property of the nodes of a label, once for each pass. Whether it is there is read from the list of the indexes of
// the server (never from the words of the error of a second CREATE INDEX, which differ between versions); an index that is there is made no
// more. When the list cannot be read the index is made and an error of it is an error. When the server refuses the create, the list is read
// again, for another writer may have made the index in between.
func (x *pass) index(ctx context.Context, label, prop string) error {
	key := label + "." + prop
	if x.indexed[key] {
		return nil
	}
	if !x.listed {
		indexes, _, err := x.cli.NodeIndexes(ctx, x.graph)
		if err != nil {
			return err
		}
		x.indexes, x.listed = indexes, true
	}
	name := strings.Trim(label, "`")
	if !x.indexes[name][prop] {
		if err := x.cli.Query(ctx, x.graph, indexQuery(label, prop), nil); err != nil {
			indexes, known, lerr := x.cli.NodeIndexes(ctx, x.graph)
			switch {
			case lerr != nil || (known && !indexes[name][prop]):
				return err
			case !known:
				return kernel.Errorf(CodeQuery, "%v (the list of the indexes of this server has a shape this client does not read, so it cannot tell whether the index is there: run praxium falkordb check)", err)
			}
		}
	}
	x.indexed[key] = true
	return nil
}

func (x *pass) putObject(ctx context.Context, row graph.ObjectRow) error {
	t, props, err := x.shaper.object(ctx, x.snap, row)
	if err != nil {
		return err
	}
	x.types[row.ID.String()] = row.TypeNo
	for _, ix := range t.indexes {
		if err := x.index(ctx, ix.label, ix.prop); err != nil {
			return err
		}
	}
	return x.add(ctx, nodeSetQuery(t.label, t.extra...),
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
	return x.add(ctx, relSetQuery(a, b, label),
		map[string]any{"id": row.ID.String(), "src": row.Src.String(), "dst": row.Dst.String(), "props": props}, &x.rels)
}

// loadAll makes the graph again from the KG: it deletes the graph, then writes every node, then every relationship.
func (x *pass) loadAll(ctx context.Context) error {
	if err := x.cli.DeleteGraph(ctx, x.graph); err != nil {
		return err
	}
	if err := x.loadObjects(ctx); err != nil {
		return err
	}
	if err := x.flush(ctx); err != nil {
		return err
	}
	if err := x.loadLinks(ctx); err != nil {
		return err
	}
	return x.flush(ctx)
}

func (x *pass) loadObjects(ctx context.Context) error {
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
			return nil
		}
		after = rows[len(rows)-1].ID
	}
}

func (x *pass) loadLinks(ctx context.Context) error {
	var after graph.LinkID
	for {
		rows, err := x.snap.ScanLinks(ctx, after, x.size)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := x.putLink(ctx, r); err != nil {
				return err
			}
		}
		if len(rows) < x.size {
			return nil
		}
		after = rows[len(rows)-1].ID
	}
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
	gone, err := x.catchUpObjects(ctx, t)
	if err != nil {
		return err
	}
	if err := x.flush(ctx); err != nil {
		return err
	}
	present, err := x.catchUpLinks(ctx, t)
	if err != nil {
		return err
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

// catchUpObjects writes the nodes of the objects that are in the KG now and gives the objects that are not.
func (x *pass) catchUpObjects(ctx context.Context, t touched) ([]graph.ObjectID, error) {
	var gone []graph.ObjectID
	for _, id := range sortedKeys(t.objects) {
		oid, err := kernel.ParseID[graph.ObjectKind](id)
		if err != nil {
			return nil, err
		}
		row, ok, err := x.snap.Object(ctx, oid)
		if err != nil {
			return nil, err
		}
		if !ok {
			gone = append(gone, oid)
		} else if err := x.putObject(ctx, row); err != nil {
			return nil, err
		}
	}
	return gone, nil
}

// catchUpLinks drops the relationships that are not in the KG now and gives the rows of those that are.
func (x *pass) catchUpLinks(ctx context.Context, t touched) ([]graph.LinkRow, error) {
	var present []graph.LinkRow
	for _, id := range sortedKeys(t.links) {
		lid, err := kernel.ParseID[graph.LinkKind](id)
		if err != nil {
			return nil, err
		}
		row, ok, err := x.snap.Link(ctx, lid)
		if err != nil {
			return nil, err
		}
		if ok {
			present = append(present, row)
		} else if err := x.dropLink(ctx, lid); err != nil {
			return nil, err
		}
	}
	return present, nil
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
	return x.add(ctx, nodeDeleteQuery(t.label), map[string]any{"id": id.String()}, &x.removed)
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
	return x.add(ctx, relDeleteQuery(a, b, label),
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

// PropertiesCopied says for each sensitivity whether a property of it is copied when the highest sensitivity of the store is max (for tests of the
// rule and for the documents that quote it).
func PropertiesCopied(reg *model.Registry, max model.Sensitivity, of []model.Sensitivity) []bool {
	s := newShaperAt(reg, max)
	out := make([]bool, len(of))
	for i, sens := range of {
		out[i] = s.allowed(model.Property{Sensitivity: sens})
	}
	return out
}
