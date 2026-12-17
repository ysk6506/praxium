package main

import (
	"context"
	"log/slog"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The event of the objects a run changed (ADR-0227): the ids of the objects that the apply of a run (or of a stream) added or changed, by type, told apart
// as the objects whose versioned values changed and the objects whose volatile values changed. The event carries ids and no value, so that what a reader
// may not see of an object (its grade) is not in it; the reader reads the object again by its id. The ids a reader may not read are taken out when the
// event is read (handlers_events.go), not here. An object that was retired is not told by its id (it is not there to read again): the counts of the event
// of the change of the KG say that rows were retired.

// changedScan is how many changed objects are looked at for one run and one kind: more than the event carries, so that it can say there are more.
const changedScan = 1000

type changedKey struct{ typ, change string }

// objectsChanged makes the events of the objects the run changed, one for each type and kind of change.
func (e *eventSink) objectsChanged(ctx context.Context, c ingestsvc.RunChange, kg string, info graph.KG) {
	if e.reg == nil || e.reg() == nil {
		return
	}
	ap := c.Applied
	var versioned, volatile []graph.ObjectID
	overflow := map[string]bool{}
	if ap.ToSeq > ap.FromSeq {
		versioned = e.versionedChanged(ctx, info.ID, ap.FromSeq, ap.ToSeq, overflow)
	}
	if ap.VolatileWritten > 0 && ap.VolatileToSeq > 0 {
		volatile = e.volatileChanged(ctx, info.ID, ap.VolatileFromSeq-1, ap.VolatileToSeq, overflow)
	}
	if len(versioned)+len(volatile) == 0 {
		return
	}
	snap, err := e.kgs.Snapshot(ctx, graph.ReadPoint{KG: info.ID, Generation: info.Generation, Kind: graph.ReadLatest})
	if err != nil {
		e.lg.Warn("praxium could not read a KG to tell of the objects it changed", slog.String("kg", kg), slog.String("error", err.Error()))
		return
	}
	groups := map[changedKey][]string{}
	e.group(ctx, snap, groups, versioned, events.ChangeVersioned)
	e.group(ctx, snap, groups, volatile, events.ChangeVolatile)
	for _, k := range changedKeys(groups) {
		ids := groups[k]
		more := overflow[k.change] || len(ids) > events.MaxObjectIDs
		if len(ids) > events.MaxObjectIDs {
			ids = ids[:events.MaxObjectIDs]
		}
		data := map[string]any{"type": k.typ, "change": k.change, "object_ids": ids, "truncated": more, "generation": info.Generation}
		if c.Run != 0 { // a chunk of an open run of a stream names no run: the run it was is gone (ADR-0228)
			data["run_id"] = kernel.RunRef(c.Run)
		}
		e.append(events.KindObjectsChanged, events.Resource{Type: "kgs", ID: kg}, kg, data)
	}
}

// group puts the objects that are still there into the groups of their type; an object that was retired since, or that cannot be read, has nothing to read
// again and is left out.
func (e *eventSink) group(ctx context.Context, snap graph.Snapshot, groups map[changedKey][]string, ids []graph.ObjectID, change string) {
	reg := e.reg()
	for _, id := range ids {
		row, ok, err := snap.Object(ctx, id)
		if err != nil || !ok {
			continue
		}
		if t, ok := reg.ObjectTypeByNo(row.TypeNo); ok {
			k := changedKey{t.Name, change}
			groups[k] = append(groups[k], id.String())
		}
	}
}

// changedKeys lists the groups by type and then by kind of change.
func changedKeys(groups map[changedKey][]string) []changedKey {
	keys := make([]changedKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].typ != keys[j].typ {
			return keys[i].typ < keys[j].typ
		}
		return keys[i].change < keys[j].change
	})
	return keys
}

// versionedChanged is the objects that the chunks after from and through to added or changed, the first changedScan of them; overflow says there are more.
func (e *eventSink) versionedChanged(ctx context.Context, kg graph.KGID, from, to int64, overflow map[string]bool) []graph.ObjectID {
	var out []graph.ObjectID
	seen := map[graph.ObjectID]bool{}
	after := from
	for after < to {
		got, err := e.kgs.AppliedChanges(ctx, kg, after, 1)
		if err != nil {
			e.lg.Warn("praxium could not read the changes of a run to tell of them", slog.String("error", err.Error()))
			return out
		}
		if len(got) == 0 || got[0].Batch.Seq > to {
			break
		}
		after = got[0].Batch.Seq
		for _, en := range got[0].Entries {
			if en.Entity != "object" || en.Change == graph.ChangeRetired {
				continue
			}
			id, err := kernel.ParseID[graph.ObjectKind](en.ID)
			if err != nil || seen[id] {
				continue
			}
			if len(out) >= changedScan {
				overflow[events.ChangeVersioned] = true
				return out
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// volatileChanged is the objects whose volatile values the light changes after from and through to name, the first changedScan of them.
func (e *eventSink) volatileChanged(ctx context.Context, kg graph.KGID, from, to int64, overflow map[string]bool) []graph.ObjectID {
	lines, err := e.kgs.LightChanges(ctx, kg, from, changedScan*4)
	if err != nil {
		e.lg.Warn("praxium could not read the light changes of a run to tell of them", slog.String("error", err.Error()))
		return nil
	}
	var out []graph.ObjectID
	seen := map[graph.ObjectID]bool{}
	for _, l := range lines {
		if l.Seq > to || seen[l.Object] {
			continue
		}
		if len(out) >= changedScan {
			overflow[events.ChangeVolatile] = true
			break
		}
		seen[l.Object] = true
		out = append(out, l.Object)
	}
	if len(lines) == changedScan*4 {
		overflow[events.ChangeVolatile] = true
	}
	return out
}
