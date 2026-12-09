package query

import (
	"context"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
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

// Flapping answers the question over the light change line the feed gives.
func (e *Engine) Flapping(ctx context.Context, in FlappingInput, feed LightFeed) (FlappingData, error) {
	var zero FlappingData
	if in.Changes == 0 {
		in.Changes = DefaultFlapChanges
	}
	if in.MinFlips == 0 {
		in.MinFlips = DefaultFlapMinFlips
	}
	switch {
	case in.Changes < 1 || in.Changes > MaxFlapChanges:
		return zero, inputf("changes", "changes %d is outside 1 to %d", in.Changes, MaxFlapChanges)
	case in.Versions < 0:
		return zero, inputf("versions", "versions %d is below 0", in.Versions)
	case in.MinFlips < 1:
		return zero, inputf("min_flips", "min_flips %d is below 1", in.MinFlips)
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
	after := max(head-int64(in.Changes), 0)
	if in.Versions > 0 {
		vs, verr := e.src.Versions(ctx, kg.ID)
		if verr != nil {
			return zero, verr
		}
		sort.Slice(vs, func(i, j int) bool { return vs[i].No < vs[j].No })
		after = 0
		if len(vs) >= in.Versions {
			after = vs[len(vs)-in.Versions].SealedSeq
		}
	}
	lines, err := feed.LightChanges(ctx, kg.ID, after, MaxFlapLines)
	if err != nil {
		return zero, err
	}
	out := FlappingData{Groups: []FlappingGroup{}, FromSeq: after, ToSeq: head, LinesRead: len(lines), Truncated: len(lines) >= MaxFlapLines}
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
	var flapping []flapKey
	for k, s := range states {
		if s.flips >= in.MinFlips {
			flapping = append(flapping, k)
		}
	}
	out.Flapping = len(flapping)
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
	if len(flapping) > maxFlapTyped {
		flapping = flapping[:maxFlapTyped]
	}
	groups := map[[2]string]*FlappingGroup{}
	for _, k := range flapping {
		row, ok, oerr := snap.Object(ctx, k.obj)
		if oerr != nil {
			return zero, oerr
		}
		if !ok {
			continue
		}
		t, ok := e.reg.ObjectTypeByNo(row.TypeNo)
		if !ok {
			continue
		}
		attr := ""
		if p, found := e.reg.PropertyByNo(k.attr); found {
			attr = p.Property.Name
		}
		if attr == "" {
			continue
		}
		g := groups[[2]string{t.Name, attr}]
		if g == nil {
			g = &FlappingGroup{ObjectType: t.Name, Attribute: attr, Examples: []string{}}
			groups[[2]string{t.Name, attr}] = g
		}
		g.Objects++
		g.Flips += states[k].flips
		if len(g.Examples) < flapExamples {
			g.Examples = append(g.Examples, k.obj.String())
		}
	}
	for _, g := range groups {
		out.Groups = append(out.Groups, *g)
	}
	sort.Slice(out.Groups, func(i, j int) bool {
		a, b := out.Groups[i], out.Groups[j]
		switch {
		case a.Flips != b.Flips:
			return a.Flips > b.Flips
		case a.ObjectType != b.ObjectType:
			return a.ObjectType < b.ObjectType
		}
		return a.Attribute < b.Attribute
	})
	return out, nil
}
