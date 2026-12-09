package observe

import (
	"context"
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
	names   map[string]int64
	attrs   map[int]*attrCount
}

// Measure reads the snapshot and gives the signals of its quality. The attributes counted are the ones the rows hold, the versioned ones; a state (a volatile
// attribute) is kept apart from the rows and is not counted here.
func Measure(ctx context.Context, snap graph.Snapshot, in MeasureInput) ([]Signal, error) {
	counts, owner, err := countObjects(ctx, snap)
	if err != nil {
		return nil, err
	}
	linked, err := linkedObjects(ctx, snap)
	if err != nil {
		return nil, err
	}
	for id, no := range owner {
		if !linked[id] {
			counts[no].orphans++
		}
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

// countObjects counts the objects of the snapshot by type, with the owner type of each, in pages.
func countObjects(ctx context.Context, snap graph.Snapshot) (map[int]*typeCount, map[graph.ObjectID]int, error) {
	counts := map[int]*typeCount{}
	owner := map[graph.ObjectID]int{}
	var after graph.ObjectID
	for {
		rows, err := snap.ScanObjects(ctx, after, scanPage)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range rows {
			after = r.ID
			tc := counts[r.TypeNo]
			if tc == nil {
				tc = &typeCount{names: map[string]int64{}, attrs: map[int]*attrCount{}}
				counts[r.TypeNo] = tc
			}
			tc.add(r)
			owner[r.ID] = r.TypeNo
		}
		if len(rows) < scanPage {
			return counts, owner, nil
		}
	}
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
	var dup int64
	for _, n := range tc.names {
		dup += n - 1
	}
	d := base(ResObjectType, t.Name, MDuplicateObjects)
	d.Value, d.Num = float64(dup), dup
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
