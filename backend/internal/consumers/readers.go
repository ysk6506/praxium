package consumers

import (
	"slices"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// Affected is a type a change reaches, with the attributes of it that are reached. No attribute means the type as a whole.
type Affected struct {
	Type       string
	Attributes []string
}

// Consumer is a caller that read something that is affected.
type Consumer struct {
	Actor      string    `json:"actor"`
	ActorKind  string    `json:"actor_kind,omitempty"`
	Channels   []string  `json:"channels"`
	Reads      int       `json:"reads"`
	LastReadAt time.Time `json:"-"`
	// Types and Attributes (as Type.Attribute) are what of the affected the caller read.
	Types      []string `json:"types"`
	Attributes []string `json:"attributes"`
}

// QueryUse is a saved query that reads something that is affected: how often it was called in the window and by whom, what of the affected it reads
// and which of the affected groups it expects.
type QueryUse struct {
	ID           string    `json:"id"`
	Calls        int       `json:"calls"`
	LastCalledAt time.Time `json:"-"`
	Callers      []string  `json:"callers"`
	Types        []string  `json:"types"`
	Groups       []string  `json:"groups"`
}

// Group is an affected group type (a derived group, such as a pair or a bundle) with the callers and the saved queries that read it.
type Group struct {
	Type         string   `json:"type"`
	Consumers    []string `json:"consumers"`
	SavedQueries []string `json:"saved_queries"`
}

// Readers is who is affected by a change, in a window: the callers that read the affected types and attributes, the saved queries that read them
// (called or not), and the affected groups with who reads them.
type Readers struct {
	Consumers    []Consumer
	SavedQueries []QueryUse
	Groups       []Group
}

// QueryReads is what the saved queries read, by their ids, as the callers worked it out from their documents (StaticReads).
type QueryReads map[string][]access.TypeRead

// touches says whether a read of the type (and attribute) is a read of what a change reaches: a change of a type touches every read of it and of its
// attributes; a change of attributes touches the reads of those attributes only.
func touches(aff []Affected, typ, attr string) bool {
	for _, a := range aff {
		if a.Type != typ {
			continue
		}
		if len(a.Attributes) == 0 || (attr != "" && slices.Contains(a.Attributes, attr)) {
			return true
		}
	}
	return false
}

// readerSet gathers what ReadersOf sums while it walks the uses.
type readerSet struct {
	aff          []Affected
	isGroup      func(typ string) bool
	byActor      map[string]*Consumer
	types        map[string]map[string]bool
	attrs        map[string]map[string]bool
	chans        map[string]map[string]bool
	called       map[string]*QueryUse
	callers      map[string]map[string]bool
	groupReaders map[string]map[string]bool
	groupQueries map[string]map[string]bool
}

func (r *readerSet) group(typ string) bool { return r.isGroup != nil && r.isGroup(typ) }

// call counts one use of a saved query.
func (r *readerSet) call(u Use) {
	q := r.called[u.SavedQuery]
	if q == nil {
		q = &QueryUse{ID: u.SavedQuery}
		r.called[u.SavedQuery] = q
		r.callers[u.SavedQuery] = map[string]bool{}
	}
	q.Calls += u.Reads
	r.callers[u.SavedQuery][u.Actor] = true
	if u.LastAt.After(q.LastCalledAt) {
		q.LastCalledAt = u.LastAt
	}
}

// read counts one use of a type or an attribute when the change touches it.
func (r *readerSet) read(u Use) {
	if !touches(r.aff, u.Type, u.Attribute) {
		return
	}
	c := r.byActor[u.Actor]
	if c == nil {
		c = &Consumer{Actor: u.Actor, ActorKind: u.ActorKind}
		r.byActor[u.Actor] = c
		r.types[u.Actor], r.attrs[u.Actor], r.chans[u.Actor] = map[string]bool{}, map[string]bool{}, map[string]bool{}
	}
	c.Reads += u.Reads
	r.chans[u.Actor][u.Channel] = true
	if u.LastAt.After(c.LastReadAt) {
		c.LastReadAt = u.LastAt
	}
	r.types[u.Actor][u.Type] = true
	if u.Attribute != "" {
		r.attrs[u.Actor][u.Type+"."+u.Attribute] = true
	}
	if r.group(u.Type) {
		addTo(r.groupReaders, u.Type, u.Actor)
	}
}

// consumers lists the callers by name.
func (r *readerSet) consumers() []Consumer {
	var out []Consumer
	for _, name := range sortedKeys(r.byActor) {
		c := r.byActor[name]
		c.Channels, c.Types, c.Attributes = sortedKeys(r.chans[name]), sortedKeys(r.types[name]), sortedKeys(r.attrs[name])
		out = append(out, *c)
	}
	return out
}

// savedQuery says what one saved query reads of what the change touches, and false when it reads none of it.
func (r *readerSet) savedQuery(id string, reads []access.TypeRead) (QueryUse, bool) {
	q := QueryUse{ID: id, Types: []string{}, Groups: []string{}}
	hit := false
	for _, rd := range reads {
		attrs := rd.Attributes
		if len(attrs) == 0 {
			attrs = []string{""}
		}
		for _, a := range attrs {
			if !touches(r.aff, rd.Type, a) {
				continue
			}
			hit = true
			q.Types = appendOnce(q.Types, rd.Type)
			if r.group(rd.Type) {
				q.Groups = appendOnce(q.Groups, rd.Type)
				addTo(r.groupQueries, rd.Type, id)
			}
		}
	}
	if !hit {
		return q, false
	}
	if c := r.called[id]; c != nil {
		q.Calls, q.LastCalledAt, q.Callers = c.Calls, c.LastCalledAt, sortedKeys(r.callers[id])
	}
	if q.Callers == nil {
		q.Callers = []string{}
	}
	sort.Strings(q.Types)
	sort.Strings(q.Groups)
	return q, true
}

// groups lists the group types the change touches, with who reads them.
func (r *readerSet) groups(have []Group) []Group {
	for _, a := range r.aff {
		if !r.group(a.Type) || slices.ContainsFunc(have, func(g Group) bool { return g.Type == a.Type }) {
			continue
		}
		have = append(have, Group{Type: a.Type, Consumers: sortedKeys(r.groupReaders[a.Type]), SavedQueries: sortedKeys(r.groupQueries[a.Type])})
	}
	sort.Slice(have, func(i, j int) bool { return have[i].Type < have[j].Type })
	return have
}

func addTo(m map[string]map[string]bool, key, val string) {
	if m[key] == nil {
		m[key] = map[string]bool{}
	}
	m[key][val] = true
}

// ReadersOf answers who reads what the affected list names. isGroup says whether a type is a group type.
func (h *History) ReadersOf(aff []Affected, queries QueryReads, isGroup func(typ string) bool) Readers {
	r := &readerSet{
		aff: aff, isGroup: isGroup,
		byActor: map[string]*Consumer{}, types: map[string]map[string]bool{}, attrs: map[string]map[string]bool{},
		chans: map[string]map[string]bool{}, called: map[string]*QueryUse{}, callers: map[string]map[string]bool{},
		groupReaders: map[string]map[string]bool{}, groupQueries: map[string]map[string]bool{},
	}
	for _, u := range h.Uses() {
		if u.Kind == KindSavedQuery {
			r.call(u)
		} else {
			r.read(u)
		}
	}
	out := Readers{Consumers: r.consumers()}
	for _, id := range sortedKeys(queries) {
		if q, ok := r.savedQuery(id, queries[id]); ok {
			out.SavedQueries = append(out.SavedQueries, q)
		}
	}
	out.Groups = r.groups(out.Groups)
	return out
}

func appendOnce(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
