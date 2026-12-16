package query

import (
	"context"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Flapping (ADR-0201, REQ-189): the states that turn over and over. The light change line records, for every volatile attribute (a state), a short mark of
// each new value (graph.LightChange); a value that goes A, B, A, B has marks that come back. A flip is a mark that equals the one before the one
// before it and not the one before it. An object and attribute with at least MinFlips flips in the window is flapping. The window is the last changes
// of the KG, or the last sealed versions. The answer counts and names no value: the mark is a hash and is not given.

// LightFeed is the part of the storage port the flapping reads: the light change line above a change number.
type LightFeed interface {
	LightChanges(ctx context.Context, kg graph.KGID, after int64, limit int) ([]graph.LightChange, error)
}

// The defaults and the bounds of the question.
const (
	DefaultFlapChanges  = 1000
	MaxFlapChanges      = 1000000
	DefaultFlapMinFlips = 2
	// MaxFlapLines is how many lines of the light change line one question reads; a window with more is cut and says so.
	MaxFlapLines = 200000
	// maxFlapTyped is how many flapping pairs are looked up for their type; the rest are counted and not grouped.
	maxFlapTyped = 5000
	flapExamples = 3
)

// FlappingInput is the question: the KG, and the window as a number of changes back from the head, or of sealed versions (which wins when it is set).
// MinFlips is how many flips make a flapping state.
type FlappingInput struct {
	KG       string
	Changes  int
	Versions int
	MinFlips int
}

// FlappingGroup is the flapping of one attribute of one object type: how many objects flap and how many flips they made together.
type FlappingGroup struct {
	ObjectType string   `json:"object_type"`
	Attribute  string   `json:"attribute"`
	Objects    int      `json:"objects"`
	Flips      int      `json:"flips"`
	Examples   []string `json:"example_object_ids"`
}

// FlappingData is the answer: the groups (most flips first), the window as change numbers, the lines read and whether the window was cut, and how many
// flapping pairs there were in all (the groups hold the first the first few thousand of them).
type FlappingData struct {
	Groups    []FlappingGroup `json:"groups"`
	FromSeq   int64           `json:"from_change_seq"`
	ToSeq     int64           `json:"to_change_seq"`
	LinesRead int             `json:"lines_read"`
	Truncated bool            `json:"truncated"`
	Flapping  int             `json:"flapping_states"`
}

type flapKey struct {
	obj  graph.ObjectID
	attr int
}

type flapState struct {
	prev, last string
	n          int
	flips      int
}

// check fills the defaults and refuses a window or a count that is out of range.
func (in *FlappingInput) check() error {
	if in.Changes == 0 {
		in.Changes = DefaultFlapChanges
	}
	if in.MinFlips == 0 {
		in.MinFlips = DefaultFlapMinFlips
	}
	switch {
	case in.Changes < 1 || in.Changes > MaxFlapChanges:
		return inputf("changes", "changes %d is outside 1 to %d", in.Changes, MaxFlapChanges)
	case in.Versions < 0:
		return inputf("versions", "versions %d is below 0", in.Versions)
	case in.MinFlips < 1:
		return inputf("min_flips", "min_flips %d is below 1", in.MinFlips)
	}
	return nil
}

// flapWindow gives the change number the window starts after.
func (e *Engine) flapWindow(ctx context.Context, kg graph.KGID, head int64, in FlappingInput) (int64, error) {
	if in.Versions == 0 {
		return max(head-int64(in.Changes), 0), nil
	}
	vs, err := e.src.Versions(ctx, kg)
	if err != nil {
		return 0, err
	}
	sort.Slice(vs, func(i, j int) bool { return vs[i].No < vs[j].No })
	if len(vs) >= in.Versions {
		return vs[len(vs)-in.Versions].SealedSeq, nil
	}
	return 0, nil
}

// flapStart is the change number the window starts after: where the question puts it, moved up to where the light changes are kept (see clipToKept).
func (e *Engine) flapStart(ctx context.Context, feed LightFeed, kg graph.KGID, head int64, in FlappingInput) (int64, error) {
	after, err := e.flapWindow(ctx, kg, head, in)
	if err != nil {
		return 0, err
	}
	return clipToKept(ctx, feed, kg, after)
}

// clipToKept moves the start of the window up to the oldest change number whose light changes the store still keeps (ADR-0240): the window is then the part of
// the window asked for that is kept, and from_change_seq says where it starts. A feed that deletes none keeps the window as it is.
func clipToKept(ctx context.Context, feed LightFeed, kg graph.KGID, after int64) (int64, error) {
	b, ok := feed.(graph.Bounds)
	if !ok {
		return after, nil
	}
	bounds, err := b.HistoryBounds(ctx, kg)
	if err != nil {
		return 0, err
	}
	return max(after, bounds.FeedFloor), nil
}

// countFlips follows the marks of every object and attribute through the lines.
func countFlips(lines []graph.LightChange) map[flapKey]*flapState {
	states := map[flapKey]*flapState{}
	for _, l := range lines {
		k := flapKey{l.Object, l.AttrNo}
		s := states[k]
		if s == nil {
			s = &flapState{}
			states[k] = s
		}
		if s.n >= 2 && l.ValueMark == s.prev && l.ValueMark != s.last {
			s.flips++
		}
		s.prev, s.last = s.last, l.ValueMark
		s.n++
	}
	return states
}

// rankFlapping lists the pairs with at least min flips, most flips first.
func rankFlapping(states map[flapKey]*flapState, min int) []flapKey {
	var flapping []flapKey
	for k, s := range states {
		if s.flips >= min {
			flapping = append(flapping, k)
		}
	}
	sort.Slice(flapping, func(i, j int) bool {
		a, b := states[flapping[i]], states[flapping[j]]
		if a.flips != b.flips {
			return a.flips > b.flips
		}
		if flapping[i].attr != flapping[j].attr {
			return flapping[i].attr < flapping[j].attr
		}
		return flapping[i].obj.String() < flapping[j].obj.String()
	})
	return flapping
}

// groupFlapping looks up the type and the attribute name of the pairs and sums them by type and attribute.
//
// A pair the caller may not read is left out (REQ-189): an object it does not read (by its type, by the values of its scope keys) and an attribute above the
// sensitivity its grants let through name nothing of the object, its type or the attribute. visible is how many pairs were kept.
func (e *Engine) groupFlapping(ctx context.Context, snap graph.Snapshot, pairs []flapKey, states map[flapKey]*flapState, rf ReadFilter) (groups []FlappingGroup, visible int, err error) {
	byType := map[[2]string]*FlappingGroup{}
	judge := &read{filter: rf}
	for _, k := range pairs {
		typeName, attr, ok, err := e.flapPair(ctx, snap, k, judge)
		if err != nil {
			return nil, 0, err
		}
		if !ok {
			continue
		}
		visible++
		key := [2]string{typeName, attr}
		g := byType[key]
		if g == nil {
			g = &FlappingGroup{ObjectType: typeName, Attribute: attr, Examples: []string{}}
			byType[key] = g
		}
		g.Objects++
		g.Flips += states[k].flips
		if len(g.Examples) < flapExamples {
			g.Examples = append(g.Examples, k.obj.String())
		}
	}
	out := []FlappingGroup{}
	for _, g := range byType {
		out = append(out, *g)
	}
	sortFlapGroups(out)
	return out, visible, nil
}

// flapPair names the type and the attribute of a pair, and says whether the caller may read it: the object is there, the model knows its type and the
// attribute, the read filter lets the object through and the attribute is not above the grade of the grants that cover the object.
func (e *Engine) flapPair(ctx context.Context, snap graph.Snapshot, k flapKey, judge *read) (typeName, attr string, ok bool, err error) {
	row, found, err := snap.Object(ctx, k.obj)
	if err != nil || !found {
		return "", "", false, err
	}
	t, hasType := e.reg.ObjectTypeByNo(row.TypeNo)
	p, hasProp := e.reg.PropertyByNo(k.attr)
	if !hasType || !hasProp || p.Property.Name == "" {
		return "", "", false, nil
	}
	if dec := e.judge(judge, row); !dec.Visible || SensitivityRank(p.Property.EffectiveSensitivity()) > SensitivityRank(dec.Cap) {
		return "", "", false, nil
	}
	return t.Name, p.Property.Name, true, nil
}

// sortFlapGroups puts the groups with the most flips first, then by type and attribute.
func sortFlapGroups(out []FlappingGroup) {
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Flips != b.Flips:
			return a.Flips > b.Flips
		case a.ObjectType != b.ObjectType:
			return a.ObjectType < b.ObjectType
		}
		return a.Attribute < b.Attribute
	})
}

// Flapping answers the question over the light change line the feed gives, for the objects and the attributes the read filter lets through (nil lets
// everything through).
func (e *Engine) Flapping(ctx context.Context, in FlappingInput, feed LightFeed, rf ReadFilter) (FlappingData, error) {
	var zero FlappingData
	if rf == nil {
		rf = AllowAll()
	}
	if err := in.check(); err != nil {
		return zero, err
	}
	kg, err := e.src.GetKG(ctx, in.KG)
	if err != nil {
		return zero, err
	}
	snap, err := e.src.Snapshot(ctx, graph.ReadPoint{KG: kg.ID, Generation: kg.Generation, Kind: graph.ReadLatest})
	if err != nil {
		return zero, err
	}
	head := snap.Info().Seq
	after, err := e.flapStart(ctx, feed, kg.ID, head, in)
	if err != nil {
		return zero, err
	}
	lines, err := feed.LightChanges(ctx, kg.ID, after, MaxFlapLines)
	if err != nil {
		return zero, err
	}
	states := countFlips(lines)
	pairs := rankFlapping(states, in.MinFlips)
	out := FlappingData{FromSeq: after, ToSeq: head, LinesRead: len(lines), Truncated: len(lines) >= MaxFlapLines, Flapping: len(pairs)}
	rest := 0
	if len(pairs) > maxFlapTyped {
		rest = len(pairs) - maxFlapTyped
		pairs = pairs[:maxFlapTyped]
	}
	var visible int
	if out.Groups, visible, err = e.groupFlapping(ctx, snap, pairs, states, rf); err != nil {
		return zero, err
	}
	if !rf.Exact() || rf.Floor() != model.SensitivityConfidential {
		// a caller that does not read everything is told of the states it reads: the pairs beyond the ones looked up are not judged, so the window is
		// said to be cut rather than counted
		out.Flapping = visible
		out.Truncated = out.Truncated || rest > 0
	}
	return out, nil
}
