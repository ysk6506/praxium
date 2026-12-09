package ingest

import (
	"context"
	"errors"
	"iter"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The making of the rows of derived datasets in the receiving (ADR-0196). The datasets a derived dataset is made of are received first, in the order of the
// plan; each page of them, after the refinements a derived dataset reads, is also put in the spool of the derived dataset (a tap of the
// Preparer). When the inputs are all in, the derived dataset is "read" like a dataset of a source: its operation reads the spools in order
// and the rows come out as pages that the receiving stages, one page at a time. A derived dataset whose input was not read whole is not made: it
// ends as not complete, so that the comparison with the raw records leaves it as it is.

// DeriveInput is what the making of a derived dataset did with the rows of one of its inputs: how many came (In), how many made a row (Through) and how
// many did not and why (Dropped). In is Through and the dropped added up.
type DeriveInput struct {
	Input   string         `json:"input"`
	In      int            `json:"in"`
	Through int            `json:"through"`
	Dropped map[string]int `json:"dropped,omitempty"`
}

// DeriveCount is what the making of a derived dataset did: the operation, a line for each input, and the rows it made.
type DeriveCount struct {
	Op     string        `json:"op"`
	Inputs []DeriveInput `json:"inputs"`
	Out    int           `json:"out"`
}

// Balanced says whether every input is accounted for: the rows that came are the rows that made a row and the rows that did not.
func (c DeriveCount) Balanced() bool {
	for _, in := range c.Inputs {
		n := in.Through
		for _, d := range in.Dropped {
			n += d
		}
		if n != in.In {
			return false
		}
	}
	return true
}

func (in *DeriveInput) drop(reason string, n int) {
	if n == 0 {
		return
	}
	if in.Dropped == nil {
		in.Dropped = map[string]int{}
	}
	in.Dropped[reason] += n
}

// Reasons rows of an input did not make a row.
const (
	DropNoValue       = "no_value"
	DropNoKey         = "no_key"
	DropNoMatch       = "no_match"
	DropDuplicateKey  = "duplicate_key"
	DropDuplicate     = "duplicate"
	DropNotListed     = "value_not_listed"
	DropDuplicateCell = "duplicate_value"
)

// DefaultDerivedGroup is the most rows of one key a derived dataset holds at once (the other side of a join for one key).
const DefaultDerivedGroup = 100_000

// deriver is the state of the derived datasets of one receiving.
type deriver struct {
	plan   *Plan
	store  SpoolStore
	rows   int
	bytes  int
	group  int
	opts   PageOptions
	budget *stageBudget
	// spools is the spool of every input of every derived dataset, by the id of the dataset and the place of the input.
	spools map[derivedAt]*spool
	counts map[string]*DeriveCount
	// whole says, by the id of a dataset, that it was read whole (true) or not (false); a dataset that is not in it was not read.
	whole map[string]string
	taps  map[string][]*tapTarget
}

type derivedAt struct {
	id string
	in int
}

// tapTarget is where the rows of a view of a dataset go: the spool of one input of one derived dataset.
type tapTarget struct {
	input string
	cols  []string
	sp    *spool
	stat  *DeriveInput
}

func newDeriver(p *Plan, opts PageOptions, in Intake, budget *stageBudget) (*deriver, error) {
	files := in.Spool
	if files == nil {
		files = new(MemorySpools).Files()
	}
	store, err := files()
	if err != nil {
		return nil, kernel.Errorf(kernel.CodeInternal, "the receiving could not make a place for the spools of the derived datasets: %v", err)
	}
	d := &deriver{plan: p, store: store, rows: in.SpoolRows, bytes: in.SpoolBytes, group: in.GroupRows, opts: opts, budget: budget,
		spools: map[derivedAt]*spool{}, counts: map[string]*DeriveCount{}, whole: map[string]string{}, taps: map[string][]*tapTarget{}}
	if d.group <= 0 {
		d.group = DefaultDerivedGroup
	}
	for _, ds := range p.Source.Datasets {
		spec := p.derived[ds.ID]
		if spec == nil {
			continue
		}
		c := &DeriveCount{Op: spec.opName(), Inputs: make([]DeriveInput, len(spec.inputs))}
		d.counts[spec.id] = c
		for i, in := range spec.inputs {
			sp := newSpool(store, d.rows, d.bytes)
			sp.onWrite = budget.addBytes
			d.spools[derivedAt{spec.id, i}] = sp
			c.Inputs[i].Input = in.id
			d.taps[in.root] = append(d.taps[in.root], &tapTarget{input: in.id, cols: in.cols, sp: sp, stat: &c.Inputs[i]})
		}
	}
	return d, nil
}

// close removes the spools and their directory.
func (d *deriver) close() {
	if d == nil {
		return
	}
	for _, sp := range d.spools {
		sp.remove()
	}
	d.store.Close()
}

func (s *derivedSpec) opName() string {
	if s.pair != nil {
		return s.pair.name()
	}
	return s.op.Op
}

// put puts a row of the view of its input in the spool of a derived dataset.
func (t *tapTarget) put(row Row) error {
	cells := make([]string, len(t.cols))
	for i, c := range t.cols {
		cells[i] = row.Fields[c]
	}
	t.stat.In++
	return t.sp.add("", row.Key, cells)
}

// tapsOf are the places the rows of a dataset are put in as they are received: one for each input of a derived dataset that the dataset gives.
func (d *deriver) tapsOf(dataset string) []*tapTarget {
	if d == nil {
		return nil
	}
	return d.taps[dataset]
}

// received tells what became of the reading of a dataset the derived datasets may be made of: it was read whole, or the text says why it was not.
func (d *deriver) received(dataset string, line DatasetIntake) {
	if d == nil {
		return
	}
	switch {
	case line.NotRead != "":
		d.whole[dataset] = "dataset " + dataset + " gave no rows: " + line.NotRead
	case line.Read == ReadSince || line.SeenOnly:
		d.whole[dataset] = "dataset " + dataset + " was read as what was seen, not whole"
	case !line.Complete:
		d.whole[dataset] = "dataset " + dataset + " was not read whole" + reasonSuffix(line.Reason)
	default:
		d.whole[dataset] = ""
	}
}

func reasonSuffix(reason string) string {
	if reason == "" {
		return ""
	}
	return ": " + reason
}

// notGiven is the reason a derived dataset cannot be made, or "" when every dataset it is made of was read whole.
func (d *deriver) notGiven(spec *derivedSpec) string {
	for _, in := range spec.inputs {
		why, ok := d.whole[in.root]
		switch {
		case !ok:
			return "dataset " + in.root + " was not given this time"
		case why != "":
			return why
		}
	}
	return ""
}

// pages gives the derived dataset as pages: the rows its operation makes of the spools, or one empty page that says why it was not made.
func (d *deriver) pages(ctx context.Context, ds Dataset) iter.Seq2[Page, error] {
	spec := d.plan.derived[ds.ID]
	return func(yield func(Page, error) bool) {
		w := NewPageWriter(ds, d.opts)
		if why := d.notGiven(spec); why != "" {
			w.Finish(yield, Completeness{Reason: "the derived dataset " + ds.ID + " is made of whole datasets: " + why})
			return
		}
		out := d.counts[spec.id]
		stopped := false
		emit := func(r derivedRow) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			out.Out++
			row := Row{Key: r.key, Where: "refinement " + spec.ref, Fields: make(map[string]string, len(spec.out))}
			for i, c := range spec.out {
				row.Fields[c] = r.cells[i]
			}
			if !w.Add(ctx, Table{Rows: []Row{row}}, nil, yield) {
				stopped = true
				return errStopMaking
			}
			return nil
		}
		note := func(t Table) {
			if !w.Add(ctx, t, nil, yield) {
				stopped = true
			}
		}
		err := d.make(ctx, spec, emit, note)
		var inc *incompleteMaking
		switch {
		case stopped, errors.Is(err, errStopMaking):
			return
		case errors.As(err, &inc):
			w.Finish(yield, Completeness{Reason: inc.reason})
		case err != nil:
			yield(Page{}, err)
		default:
			w.Finish(yield, Completeness{Complete: true})
		}
	}
}

// errStopMaking says the reader of the pages left the loop.
var errStopMaking = errors.New("the reader of the pages stopped")

// incompleteMaking is the error of a making that cannot give a right answer for what it was given, for the dataset to be not complete.
type incompleteMaking struct{ reason string }

func (e *incompleteMaking) Error() string { return e.reason }

// derivedRow is a row a derived dataset's operation makes: the natural key and the cells in the order of the columns of the dataset.
type derivedRow struct {
	key   string
	cells []string
}

// make runs the operation of a derived dataset over its spools. emit takes the rows; note takes the lines that are no row (a value a pivot does not list).
func (d *deriver) make(ctx context.Context, spec *derivedSpec, emit func(derivedRow) error, note func(Table)) error {
	if spec.pair != nil {
		return d.makePairs(ctx, spec, emit)
	}
	switch spec.op.Op {
	case OpExpandRows:
		return d.makeExpand(spec, emit)
	case OpUnion:
		return d.makeUnion(spec, emit)
	case OpDedupe:
		return d.makeDedupe(spec, emit)
	case OpPivot:
		return d.makePivot(spec, emit, note)
	case OpJoin:
		return d.makeJoin(spec, emit)
	}
	return kernel.Errorf(kernel.CodeInternal, "derived dataset %s: operation %q is not one that makes rows", spec.id, spec.op.Op)
}

// uniqueRows reads an input of a derived dataset in the order of the keys, one row for each key: the row that came last, as the comparison with the raw
// records uses the last of a key. The rows that came before it are told to dropped.
func (d *deriver) uniqueRows(spec *derivedSpec, at int, each func(spoolRec) error) error {
	sp := d.spools[derivedAt{spec.id, at}]
	src, err := sp.open()
	if err != nil {
		return err
	}
	defer src.close()
	stat := &d.counts[spec.id].Inputs[at]
	p := newPeeked(src)
	for {
		first, ok := p.head()
		if !ok {
			return p.err
		}
		last := p.take()
		n := 1
		for {
			next, more := p.head()
			if !more || next.key != first.key {
				break
			}
			n++
			if t := p.take(); t.seq > last.seq {
				last = t
			}
		}
		stat.drop(DropDuplicateKey, n-1)
		if err := each(last); err != nil {
			return err
		}
	}
}

// resorted puts the unique rows of an input in a spool of its own, ordered by what the operation groups by.
func (d *deriver) resorted(spec *derivedSpec, at int, sortKey func(cells []string) string) (*spool, error) {
	sp := newSpool(d.store, d.rows, d.bytes)
	sp.onWrite = d.budget.addBytes
	err := d.uniqueRows(spec, at, func(r spoolRec) error { return sp.add(sortKey(r.cells), r.key, r.cells) })
	if err != nil {
		sp.remove()
		return nil, err
	}
	return sp, nil
}

// colIndex gives the place of every column of a list.
func colIndex(cols []string) map[string]int {
	m := make(map[string]int, len(cols))
	for i, c := range cols {
		m[c] = i
	}
	return m
}

// textsOf are the trimmed cells at the places, joined into one text; empty says that one of them has no value.
func textsOf(cells []string, at []int) (joined string, empty bool) {
	parts := make([]string, len(at))
	for i, a := range at {
		parts[i] = strings.TrimSpace(cells[a])
		if parts[i] == "" {
			empty = true
		}
	}
	return strings.Join(parts, keySep), empty
}

func placesOf(index map[string]int, names []string) []int {
	out := make([]int, len(names))
	for i, n := range names {
		out[i] = index[n]
	}
	return out
}

// reorder gives the cells of a row of columns `from` in the order of the columns `to`.
func reorder(cells, from, to []string) []string {
	index := colIndex(from)
	out := make([]string, len(to))
	for i, c := range to {
		out[i] = cells[index[c]]
	}
	return out
}
