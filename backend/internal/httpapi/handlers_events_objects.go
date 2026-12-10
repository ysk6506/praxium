package httpapi

import (
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The events of the objects that changed as a reader picks and sees them (ADR-0227): the type and object_id of the query, the cut of an event to the
// ids asked for, and the judgement of which objects of an event the subject may read (ADR-0213).

// maxEventObjects is how many object ids one read of events may name.
const maxEventObjects = 100

// isObjectParam says whether the parameter of a read of events picks the events of objects.
func isObjectParam(key string) bool { return key == "type" || key == "object_id" }

// eventObjectParam takes the parameter type or object_id into the query.
func (c *call) eventObjectParam(q *eventQuery, key, value string) bool {
	if key == "type" {
		return c.eventTypes(q, value)
	}
	return c.eventObjects(q, value)
}

func (c *call) eventTypes(q *eventQuery, value string) bool {
	q.types = map[string]bool{}
	for _, t := range splitList(value) {
		if !(events.Field{Type: events.FieldTypeName}).Valid(t) {
			return c.badEventParam("type", map[string]any{"value": t})
		}
		q.types[t] = true
	}
	return len(q.types) > 0 || c.badEventParam("type", nil)
}

func (c *call) eventObjects(q *eventQuery, value string) bool {
	if q.objects == nil {
		q.objects = map[string]bool{}
	}
	for _, id := range splitList(value) {
		if !(events.Field{Type: events.FieldID}).Valid(id) || len(q.objects) >= maxEventObjects {
			return c.badEventParam("object_id", map[string]any{"max": maxEventObjects})
		}
		q.objects[id] = true
	}
	return len(q.objects) > 0 || c.badEventParam("object_id", nil)
}

// cut is the event as the query that picks it wants it: an event of the objects that changed is left with the ids the query names. It says false for an
// event that has none of them and does not say that more changed (a truncated event goes on, because the object may be among those it does not list).
func (q eventQuery) cut(ev events.Event) (events.Event, bool) {
	if q.objects == nil || ev.Kind != events.KindObjectsChanged {
		return ev, true
	}
	ids, _ := ev.Data["object_ids"].([]string)
	kept := []string{}
	for _, id := range ids {
		if q.objects[id] {
			kept = append(kept, id)
		}
	}
	more, _ := ev.Data["truncated"].(bool)
	if len(kept) == 0 && !more {
		return ev, false
	}
	data := make(map[string]any, len(ev.Data))
	for name, v := range ev.Data {
		data[name] = v
	}
	data["object_ids"] = kept
	ev.Data = data
	return ev, true
}

// objectsSeen is the event of the objects that changed as the subject may read them: the ids of the objects it may not read (by the type or by the values
// of the scope keys of the object, the judgement every read of an object makes, ADR-0213) are taken out, and an event that is left with none is not for it.
// A subject that reads the whole KG sees the event as it is. The event carries no value. The flag truncated stays as it is: it says to read the type again,
// and what is read again is what the subject may read.
func (s seeing) objectsSeen(ev events.Event) (events.Event, bool) {
	ids, _ := ev.Data["object_ids"].([]string)
	if len(ids) == 0 {
		return ev, false
	}
	req := kgread.Request{Subject: s.subject, KG: ev.KG}
	objs := make([]graph.ObjectID, 0, len(ids))
	for _, id := range ids {
		o, err := kernel.ParseID[graph.ObjectKind](id)
		if err != nil {
			return ev, false
		}
		objs = append(objs, o)
	}
	seen, problem := s.c.v().read.VisibleObjects(s.c.r.Context(), req, objs)
	if problem != nil || len(seen) == 0 {
		return ev, false
	}
	if len(seen) == len(ids) {
		return ev, true
	}
	kept := make([]string, len(seen))
	for i, o := range seen {
		kept[i] = o.String()
	}
	data := make(map[string]any, len(ev.Data))
	for name, v := range ev.Data {
		data[name] = v
	}
	data["object_ids"] = kept
	ev.Data = data
	return ev, true
}
