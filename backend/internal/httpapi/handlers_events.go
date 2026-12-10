package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The events of the server (ADR-0184, rest-api.md 3-10): GET /v1/events reads them by number, GET /v1/events/stream sends them as they
// happen, and GET /v1/catalog/event-codes is the list of their kinds.

// The limits of the routes of events. The connection limit and the intervals are assumptions (agent-integration.md 11).
const (
	// DefaultEventConnections is how many streams one account may keep open (REQ-537).
	DefaultEventConnections = 5
	// DefaultEventHeartbeat is how often a stream sends a line so that a proxy does not close it.
	DefaultEventHeartbeat = 15 * time.Second
	// DefaultEventRecheck is how often a stream asks again whether its account and token are still good (30 seconds is the longest an
	// account that is disabled or a token that is revoked may go on getting events, access-control.md 11).
	DefaultEventRecheck = 15 * time.Second

	defaultEventLimit = 100
	maxEventLimit     = 500
	scanBatch         = 256
)

// eventStreams counts the open streams of each account.
type eventStreams struct {
	mu    sync.Mutex
	count map[string]int
}

// take counts a stream of the account and says whether it is within the limit.
func (e *eventStreams) take(account string, limit int) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.count == nil {
		e.count = map[string]int{}
	}
	if e.count[account] >= limit {
		return false
	}
	e.count[account]++
	return true
}

func (e *eventStreams) release(account string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.count[account]--; e.count[account] <= 0 {
		delete(e.count, account)
	}
}

func eventRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/events", reader, (*call).listEvents),
		{method: "GET", path: "/v1/events/stream", roles: reader, handle: (*call).streamEvents, stream: true},
		get("/v1/catalog/event-codes", authed, listHandler(func(l *registryLists) *listDef { return l.eventCodes })),
	}
}

// eventQuery is what the two reads of events share: where to go on from and what to pick.
type eventQuery struct {
	since    string
	kinds    map[string]bool
	resource *events.Resource
	kg       string
	limit    int
	// types and objects pick the events of the objects that changed (ADR-0227): the types they are of and the ids of the objects. Either one set picks only
	// those events, and an event is cut to the ids that were named.
	types   map[string]bool
	objects map[string]bool
}

// maxEventObjects is how many object ids one read of events may name.
const maxEventObjects = 100

// parseEventQuery reads the parameters of the reads of events. A parameter it does not know is refused, as is a value out of the lists.
// The list takes limit and cursor (the same event_id as since); the stream takes neither.
func (c *call) parseEventQuery(list bool) (eventQuery, bool) {
	q := eventQuery{limit: defaultEventLimit}
	for key, values := range c.r.URL.Query() {
		if !c.eventParam(&q, key, values[len(values)-1], list) {
			return q, false
		}
	}
	return q, true
}

// eventParam takes one parameter into the query and answers the problem when it cannot.
func (c *call) eventParam(q *eventQuery, key, value string, list bool) bool {
	switch {
	case key == "since" || (key == "cursor" && list):
		if q.since != "" && q.since != value {
			return c.badEventParam(key, nil)
		}
		q.since = value
	case key == "kg":
		q.kg = value
	case key == "kinds":
		return c.eventKinds(q, value)
	case key == "resource":
		return c.eventResource(q, value)
	case key == "type":
		return c.eventTypes(q, value)
	case key == "object_id":
		return c.eventObjects(q, value)
	case key == "limit" && list:
		return c.eventLimit(q, value)
	default:
		c.fail("invalid_input.param_unknown", map[string]any{"param": key})
		return false
	}
	return true
}

func (c *call) eventResource(q *eventQuery, value string) bool {
	typ, id, ok := strings.Cut(value, ":")
	if !ok || typ == "" || id == "" {
		return c.badEventParam("resource", map[string]any{"expected": "<type>:<id>"})
	}
	q.resource = &events.Resource{Type: typ, ID: id}
	return true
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

func (c *call) eventLimit(q *eventQuery, value string) bool {
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > maxEventLimit {
		c.fail("invalid_input.limit_invalid", nil)
		return false
	}
	q.limit = n
	return true
}

func (c *call) eventKinds(q *eventQuery, value string) bool {
	q.kinds = map[string]bool{}
	for _, k := range splitList(value) {
		if _, ok := events.KindOf(k); !ok {
			return c.badEventParam("kinds", map[string]any{"value": k})
		}
		q.kinds[k] = true
	}
	return true
}

func (c *call) badEventParam(param string, extra map[string]any) bool {
	params := map[string]any{"param": param}
	for k, v := range extra {
		params[k] = v
	}
	c.fail("invalid_input.param_invalid", params)
	return false
}

// matches says whether an event is one the query picks.
func (q eventQuery) matches(ev events.Event) bool {
	switch {
	case len(q.kinds) > 0 && !q.kinds[ev.Kind]:
		return false
	case q.kg != "" && ev.KG != q.kg:
		return false
	case q.resource != nil && ev.Resource != *q.resource:
		return false
	case (q.types != nil || q.objects != nil) && ev.Kind != events.KindObjectsChanged:
		return false
	case q.types != nil:
		t, _ := ev.Data["type"].(string)
		return q.types[t]
	}
	return true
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

// seeing is a subject as the reads of events know it: who it is and what it may read, which a stream takes anew while it is open.
type seeing struct {
	c       *call
	subject access.Subject
}

// see gives the event as the subject may read it, or false when the subject may not read what it is about (REQ-537, REQ-1231). The KG of the event is
// asked first: a subject with no grant in it gets nothing of it (as a read of it is not found), and so is the source of a run, which the grants of the
// subject must cover (the source scope reads the runs of a source, access-control.md 5-1). An event of a change of a KG names the types it changed; those
// the subject may not read go out of its counts, and an event that is left with no count of what the subject may read is not for it. An event of a
// change with no count (volatile values and change numbers only) says a KG moved and not what, so it goes only to a subject that reads every object of
// the KG: to one that reads some types or some rows the word that "something changed" is itself a sign of what it may not read (ADR-0213). Which events
// are not for the subject is not told: the ids say nothing of their number.
func (s seeing) see(ev events.Event) (events.Event, bool) {
	k, ok := events.KindOf(ev.Kind)
	if !ok || !s.c.s.authz.Decide(s.subject, access.Ability(k.Ability), access.Target{Kind: ev.Resource.Type, ID: ev.Resource.ID}).Allowed || !s.inScope(ev) {
		return ev, false
	}
	switch ev.Kind {
	case events.KindIssueOpened, events.KindIssueRecurred, events.KindIssueResolved:
		return ev, s.alertSeen(ev)
	case events.KindKGChanged:
		return s.changeSeen(ev)
	case events.KindObjectsChanged:
		return s.objectsSeen(ev)
	}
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

// alertSeen says whether the subject sees the root cause of an alert (ADR-0216): an event of an alert is about the resource the problem began in, and a subject
// that does not read that resource is not told of it.
func (s seeing) alertSeen(ev events.Event) bool {
	kind, _ := ev.Data["root_kind"].(string)
	id, _ := ev.Data["root_id"].(string)
	return s.c.v().read.AlertSeen(s.c.r.Context(), s.subject, ev.KG, kind, id)
}

// inScope says whether the KG and the source of the event are in the scope of the subject. The grants are read in the KG of the event; grants that cannot
// be read show nothing (ADR-0194). The runs of a source are of the KG they ran against: a caller whose grant is of that source and that reads no object of
// the KG is in it.
func (s seeing) inScope(ev events.Event) bool {
	in, problem := s.c.v().read.GrantedIn(s.c.r.Context(), s.subject, ev.KG)
	if problem != nil || !in {
		return false
	}
	src, _ := ev.Data["source_id"].(string)
	return src == "" || s.sourceSeen(src)
}

// changeSeen is the event of a change of a KG as the subject may read it: a change of the KG is of its objects, so for a caller that reads none of them it is
// not for it, and the counts keep the rows it may read.
func (s seeing) changeSeen(ev events.Event) (events.Event, bool) {
	filter, problem := s.c.v().read.ReadFilter(s.c.r.Context(), kgread.Request{Subject: s.subject, KG: ev.KG})
	if problem != nil {
		return ev, false
	}
	counts, has := ev.Data["counts"].([]events.Count)
	if !has || len(counts) == 0 {
		return ev, filter.Exact()
	}
	shown := []events.Count{}
	for _, n := range counts {
		if s.countVisible(n, filter) {
			shown = append(shown, n)
		}
	}
	if len(shown) == 0 {
		return ev, false
	}
	data := make(map[string]any, len(ev.Data))
	for name, v := range ev.Data {
		data[name] = v
	}
	data["counts"] = shown
	ev.Data = data
	return ev, true
}

// sourceSeen says whether the subject reads the definition and the runs of the source: the source scope of its grants.
func (s seeing) sourceSeen(id string) bool {
	return s.c.s.authz.Decide(s.subject, access.AbilityReadDefinitions, access.Target{Kind: "source", ID: id}).Allowed
}

// countVisible says whether the subject may read the rows a count is of (tallyShown: the one rule of the counts of an event and of the report of a run).
func (s seeing) countVisible(n events.Count, filter query.ReadFilter) bool {
	return tallyShown(s.c.v().reg, filter, n.Kind, n.Type)
}

// scan reads the events after the place that the subject may see and the query picks, up to limit, and gives where it got to: the place after
// the last event it looked at, so that the next read goes on from there. more says that events are left after it.
func (c *call) scan(s seeing, q eventQuery, p events.Position, limit int) (out []events.Event, to events.Position, more bool, err error) {
	log := c.s.events
	to = p
	for {
		batch, _, err := log.Read(to, scanBatch)
		if err != nil {
			return out, to, false, err
		}
		for _, ev := range batch {
			if len(out) >= limit {
				return out, to, true, nil
			}
			to = ev.Place()
			if !q.matches(ev) {
				continue
			}
			if shown, ok := s.see(ev); ok {
				if shown, ok = q.cut(shown); ok {
					out = append(out, shown)
				}
			}
		}
		if len(batch) < scanBatch {
			return out, to, false, nil
		}
	}
}

// startPlace is where a read of events begins: after the id of since, or at the start of the log (a read by number) or at its end (a stream).
func (c *call) startPlace(since string, fresh func() events.Position) (events.Position, bool) {
	if since == "" {
		return fresh(), true
	}
	p, err := c.s.events.After(since)
	switch {
	case errors.Is(err, events.ErrIDMalformed):
		c.fail("invalid_input.param_invalid", map[string]any{"param": "since"})
	case errors.Is(err, events.ErrTooOld):
		c.fail("stale.since_too_old", sinceTooOldParams(err))
	default:
		return p, true
	}
	return p, false
}

// sinceTooOldParams says why a since cannot be gone on from: the server was restarted since the id was given (the events are in its memory, and the
// ones between the id and now are not known), or the events after it are no longer kept (ADR-0212). Either way the reader reads the state again.
func sinceTooOldParams(err error) map[string]any {
	if errors.Is(err, events.ErrRestarted) {
		return map[string]any{"reason": "server_restarted"}
	}
	return map[string]any{"reason": "not_kept"}
}

// listEvents serves GET /v1/events: the events after since that the subject may read, at most limit of them.
func (c *call) listEvents() {
	q, ok := c.parseEventQuery(true)
	if !ok {
		return
	}
	p, ok := c.startPlace(q.since, c.s.events.Start)
	if !ok {
		return
	}
	got, to, more, err := c.scan(seeing{c, c.subject}, q, p, q.limit)
	if errors.Is(err, events.ErrTooOld) {
		c.fail("stale.since_too_old", sinceTooOldParams(err))
		return
	}
	if got == nil {
		got = []events.Event{}
	}
	var next any
	if id := c.s.events.ID(to); id != "" {
		next = id
	}
	var reason any
	if more {
		reason = "more_events"
	}
	meta := map[string]any{"result_complete": map[string]any{"returned": len(got), "truncated": more, "reason": reason, "next_cursor": next}}
	if !c.s.eventsFed {
		// a server that has nothing that makes events (it was not started with -source-ingestion) answers with an empty list that is not "nothing happened"
		meta["events"] = map[string]any{"served": false, "reason": "no_event_source"}
	}
	c.ok(got, meta)
}

// streamEvents serves GET /v1/events/stream: the events as they are appended, from after the id of Last-Event-ID or since, or from now. The
// stream ends when the client goes, the server shuts down, or the account or the token stops being good.
func (c *call) streamEvents() {
	q, ok := c.parseEventQuery(false)
	if !ok {
		return
	}
	since := c.r.Header.Get("Last-Event-ID")
	if since == "" {
		since = q.since
	}
	p, ok := c.startPlace(since, c.s.events.End)
	if !ok {
		return
	}
	account := string(c.subject.Kind) + ":" + c.subject.ID
	if !c.s.streams.take(account, c.s.eventConns) {
		c.fail("rate_limited.concurrency", map[string]any{"limit": c.s.eventConns, "what": "event_streams"})
		return
	}
	defer c.s.streams.release(account)
	rc := http.NewResponseController(c.w)
	h := c.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	c.w.WriteHeader(http.StatusOK)
	if _, err := c.w.Write([]byte("retry: 3000\n\n")); err != nil || rc.Flush() != nil {
		return
	}
	c.pump(rc, q, p)
}

// pump sends the events to the client until one of the ends of a stream.
func (c *call) pump(rc *http.ResponseController, q eventQuery, p events.Position) {
	beat, recheck := time.NewTicker(c.s.eventBeat), time.NewTicker(c.s.eventRecheck)
	defer beat.Stop()
	defer recheck.Stop()
	subject := c.subject
	for {
		changed := c.s.events.Changed() // taken before the read, so that an event appended after it wakes the wait below
		got, to, _, err := c.scan(seeing{c, subject}, q, p, scanBatch)
		if err != nil {
			c.sendEnd(rc, "stale.since_too_old")
			return
		}
		if !c.sendAll(rc, got) {
			return
		}
		p = to
		if len(got) == scanBatch {
			continue
		}
		var ok bool
		if subject, ok = c.wait(rc, changed, beat.C, recheck.C, subject); !ok {
			return
		}
	}
}

func (c *call) sendAll(rc *http.ResponseController, got []events.Event) bool {
	for _, ev := range got {
		if !c.send(rc, ev) {
			return false
		}
	}
	return true
}

// wait blocks until there may be something to send: an event was appended, or a line is due to keep the stream alive, or the account is
// asked again (the subject it gives is as it is now). ok is false when the stream is to end.
func (c *call) wait(rc *http.ResponseController, changed <-chan struct{}, beat, recheck <-chan time.Time, subject access.Subject) (access.Subject, bool) {
	select {
	case <-changed:
	case <-beat:
		if _, err := c.w.Write([]byte(": keep-alive\n\n")); err != nil || rc.Flush() != nil {
			return subject, false
		}
	case <-recheck:
		return c.stillGood()
	case <-c.s.drain:
		return subject, false
	case <-c.r.Context().Done():
		return subject, false
	}
	return subject, true
}

// stillGood asks again whether the token of the stream is accepted and may still read; it gives the subject as it is now.
func (c *call) stillGood() (access.Subject, bool) {
	who := kgread.Caller{Key: c.clientKey(), Path: c.r.URL.Path, Trace: c.trace}
	fresh, problem := c.s.gate.Authenticate(c.r.Context(), who, c.r.Header.Get("Authorization"))
	if problem != nil || c.s.gate.Authorize(fresh, reader) != nil {
		return fresh, false
	}
	return fresh, true
}

// send writes one event as a server-sent event: its id, its kind and the event as JSON.
func (c *call) send(rc *http.ResponseController, ev events.Event) bool {
	body, err := json.Marshal(ev)
	if err != nil {
		return true
	}
	if _, err := c.w.Write([]byte("id: " + ev.ID + "\nevent: " + ev.Kind + "\ndata: " + string(body) + "\n\n")); err != nil {
		return false
	}
	return rc.Flush() == nil
}

// sendEnd tells a stream that cannot go on why, as an event of its own that has no id, and the stream ends.
func (c *call) sendEnd(rc *http.ResponseController, code string) {
	_, _ = c.w.Write([]byte("event: stream_ended\ndata: {\"code\":\"" + code + "\"}\n\n"))
	_ = rc.Flush()
}

// eventCodeList is the list of the kinds of events, the codes of the stream and of since (REQ-203).
func eventCodeList() *listDef {
	d := &listDef{}
	for _, k := range events.Kinds() {
		fields := make([]map[string]any, 0, len(k.Fields))
		for _, f := range k.Fields {
			fields = append(fields, map[string]any{"name": f.Name, "type": string(f.Type), "optional": f.Optional, "meaning": f.Meaning})
		}
		out := map[string]any{"code": k.Code, "group": k.Group, "severity": k.Severity, "meaning": k.Meaning, "check": k.Check, "action": k.Action,
			"resource": k.Resource, "fields": fields}
		d.rows = append(d.rows, row{id: k.Code, vals: map[string]any{"group": k.Group, "severity": k.Severity, "code": k.Code}, out: out})
	}
	return finish(d)
}
