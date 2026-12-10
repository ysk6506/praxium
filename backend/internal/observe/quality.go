package observe

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The quality of a KG (REQ-150, data-observability.md 3): how full the attributes are, how much of what is there is a fact, an assumption or not known, which
// objects no link reaches, which share a name, and how many records lost to another source. It is measured from a snapshot of the KG once for each point and
// kept as signals of the window version, so that two points can be compared. The measure reads the objects and the links once and keeps counts: no value of
// an object leaves it.

// scanPage is how many rows one read of the snapshot takes.
const scanPage = 2000

// MeasureInput says what a measure is of: the KG, the time and the change number it stands for, the sealed version when the point is one (empty for the
// head), the definition set, the model the types and attributes are named by, and the number of records that lost to another source, which the runs say.
type MeasureInput struct {
	KG        string
	At        time.Time
	Seq       int64
	Version   string
	Set       int64
	Registry  *model.Registry
	Conflicts int64
}

type attrCount struct{ present, fact, assumed int64 }

type typeCount struct {
	objects int64
	orphans int64
	// dup is the objects that repeat the name of another one of the type.
	dup   int64
	attrs map[int]*attrCount
	// names is kept by the scan of a snapshot of a store that cannot count (the memory of the KG is the memory of the store there); dup is made of it.
	names map[string]int64
}

// ErrHeadBusy is the answer of a measure of a KG whose head is being written: its quality is not measured now, and the next round measures it.
var ErrHeadBusy = errors.New("the head of the KG is being written")

// Measure gives the signals of the quality of the snapshot. A store that counts (graph.QualityCounter: the database of the KG) gives the counts, and the
// memory the measure needs is the types and attributes of the KG. Another store is read page by page and its objects are counted as they come (ADR-0219). The
// attributes counted are the ones the rows hold, the versioned ones; a state (a volatile attribute) is kept apart from the rows and is not counted here.
func Measure(ctx context.Context, snap graph.Snapshot, in MeasureInput) ([]Signal, error) {
	counts, err := countQuality(ctx, snap)
	if err != nil {
		return nil, err
	}
	base := func(kind, id, metric string) Signal {
		return Signal{KG: in.KG, Kind: kind, ID: id, Metric: metric, Window: WindowVersion, At: in.At, Seq: in.Seq, Version: in.Version, Set: in.Set}
	}
	var out []Signal
	nos := make([]int, 0, len(counts))
	for no := range counts {
		nos = append(nos, no)
	}
	sort.Ints(nos)
	for _, no := range nos {
		t, ok := in.Registry.ObjectTypeByNo(no)
		if !ok || !SafeText(t.Name) {
			continue
		}
		out = append(out, typeSignals(base, in.Registry, t, counts[no])...)
	}
	if !SafeText(in.KG) {
		return out, nil
	}
	c := base(ResKG, in.KG, MSourceConflicts)
	c.Value, c.Num = float64(in.Conflicts), in.Conflicts
	return append(out, c), nil
}

// countQuality counts the snapshot by type: by the store when it can, else by reading it.
func countQuality(ctx context.Context, snap graph.Snapshot) (map[int]*typeCount, error) {
	if qc, ok := snap.(graph.QualityCounter); ok {
		list, counted, err := qc.QualityCounts(ctx)
		if err != nil {
			return nil, err
		}
		if !counted {
			return nil, ErrHeadBusy
		}
		out := make(map[int]*typeCount, len(list))
		for _, t := range list {
			tc := &typeCount{objects: t.Objects, orphans: t.Orphans, dup: t.Duplicates, attrs: make(map[int]*attrCount, len(t.Attrs))}
			for no, a := range t.Attrs {
				tc.attrs[no] = &attrCount{present: a.Present, fact: a.Fact, assumed: a.Assumed}
			}
			out[t.TypeNo] = tc
		}
		return out, nil
	}
	return scanQuality(ctx, snap)
}

// scanQuality counts a snapshot that is read in pages: the objects that a link is at come first (the one set that grows with the links), and each object is
// counted when it is read and not kept.
func scanQuality(ctx context.Context, snap graph.Snapshot) (map[int]*typeCount, error) {
	linked, err := linkedObjects(ctx, snap)
	if err != nil {
		return nil, err
	}
	counts := map[int]*typeCount{}
	var after graph.ObjectID
	for {
		rows, err := snap.ScanObjects(ctx, after, scanPage)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			after = r.ID
			tc := counts[r.TypeNo]
			if tc == nil {
				tc = &typeCount{names: map[string]int64{}, attrs: map[int]*attrCount{}}
				counts[r.TypeNo] = tc
			}
			tc.add(r)
			if !linked[r.ID] {
				tc.orphans++
			}
		}
		if len(rows) < scanPage {
			break
		}
	}
	for _, tc := range counts {
		for _, n := range tc.names {
			tc.dup += n - 1
		}
		tc.names = nil
	}
	return counts, nil
}

// add counts one object: itself, its name and the attributes that hold a value, by grade.
func (tc *typeCount) add(r graph.ObjectRow) {
	tc.objects++
	if name := strings.ToLower(r.Name); name != "" {
		tc.names[name]++
	}
	for no, a := range r.Attrs {
		ac := tc.attrs[no]
		if ac == nil {
			ac = &attrCount{}
			tc.attrs[no] = ac
		}
		if a.Value == nil {
			continue
		}
		ac.present++
		switch a.Grade {
		case model.GradeFact:
			ac.fact++
		case model.GradeAssumed:
			ac.assumed++
		}
	}
}

// linkedObjects is the objects that are an end of a link of the snapshot.
func linkedObjects(ctx context.Context, snap graph.Snapshot) (map[graph.ObjectID]bool, error) {
	linked := map[graph.ObjectID]bool{}
	var after graph.LinkID
	for {
		rows, err := snap.ScanLinks(ctx, after, scanPage)
		if err != nil {
			return nil, err
		}
		for _, l := range rows {
			after = l.ID
			linked[l.Src], linked[l.Dst] = true, true
		}
		if len(rows) < scanPage {
			return linked, nil
		}
	}
}

// typeSignals is the signals of one type: how many objects, how many stand alone, how many repeat a name, and the fill and the grade of its attributes.
func typeSignals(base func(kind, id, metric string) Signal, reg *model.Registry, t model.ObjectType, tc *typeCount) []Signal {
	total := base(ResObjectType, t.Name, MObjectsTotal)
	total.Value, total.Num = float64(tc.objects), tc.objects
	out := []Signal{total, ratio(base(ResObjectType, t.Name, MOrphanObjects), tc.orphans, tc.objects)}
	d := base(ResObjectType, t.Name, MDuplicateObjects)
	d.Value, d.Num = float64(tc.dup), tc.dup
	out = append(out, d)
	for _, p := range reg.EffectiveProperties(t.ID) {
		if p.EffectiveHistory() != model.HistoryVersioned || p.AttrNo == 0 || !SafeText(t.Name+"."+p.Name) {
			continue
		}
		ac := tc.attrs[p.AttrNo]
		if ac == nil {
			ac = &attrCount{}
		}
		id := t.Name + "." + p.Name
		unknown := tc.objects - ac.fact - ac.assumed
		out = append(out,
			ratio(base(ResAttribute, id, MAttributeFill), ac.present, tc.objects),
			ratio(base(ResAttribute, id, MGradeFact), ac.fact, tc.objects),
			ratio(base(ResAttribute, id, MGradeAssumed), ac.assumed, tc.objects),
			ratio(base(ResAttribute, id, MGradeUnknown), unknown, tc.objects))
	}
	return out
}
