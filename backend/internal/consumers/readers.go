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

// ReadersOf answers who reads what the affected list names. isGroup says whether a type is a group type.
func (h *History) ReadersOf(aff []Affected, queries QueryReads, isGroup func(typ string) bool) Readers {
	var out Readers
	byActor := map[string]*Consumer{}
	types := map[string]map[string]bool{}
	attrs := map[string]map[string]bool{}
	chans := map[string]map[string]bool{}
	called := map[string]*QueryUse{}
	callers := map[string]map[string]bool{}
	groupReaders := map[string]map[string]bool{}
	for _, u := range h.Uses() {
		switch u.Kind {
		case KindSavedQuery:
			q := called[u.SavedQuery]
			if q == nil {
				q = &QueryUse{ID: u.SavedQuery}
				called[u.SavedQuery] = q
				callers[u.SavedQuery] = map[string]bool{}
			}
			q.Calls += u.Reads
			callers[u.SavedQuery][u.Actor] = true
			if u.LastAt.After(q.LastCalledAt) {
				q.LastCalledAt = u.LastAt
			}
			continue
		}
		if !touches(aff, u.Type, u.Attribute) {
			continue
		}
		c := byActor[u.Actor]
		if c == nil {
			c = &Consumer{Actor: u.Actor, ActorKind: u.ActorKind}
			byActor[u.Actor] = c
			types[u.Actor], attrs[u.Actor], chans[u.Actor] = map[string]bool{}, map[string]bool{}, map[string]bool{}
		}
		c.Reads += u.Reads
		chans[u.Actor][u.Channel] = true
		if u.LastAt.After(c.LastReadAt) {
			c.LastReadAt = u.LastAt
		}
		types[u.Actor][u.Type] = true
		if u.Attribute != "" {
			attrs[u.Actor][u.Type+"."+u.Attribute] = true
		}
		if isGroup != nil && isGroup(u.Type) {
			if groupReaders[u.Type] == nil {
				groupReaders[u.Type] = map[string]bool{}
			}
			groupReaders[u.Type][u.Actor] = true
		}
	}
	for _, name := range sortedKeys(byActor) {
		c := byActor[name]
		c.Channels, c.Types, c.Attributes = sortedKeys(chans[name]), sortedKeys(types[name]), sortedKeys(attrs[name])
		out.Consumers = append(out.Consumers, *c)
	}
	groupQueries := map[string]map[string]bool{}
	for _, id := range sortedKeys(queries) {
		q := QueryUse{ID: id, Types: []string{}, Groups: []string{}}
		hit := false
		for _, r := range queries[id] {
			rs := r.Attributes
			if len(rs) == 0 {
				rs = []string{""}
			}
			for _, a := range rs {
				if touches(aff, r.Type, a) {
					hit = true
					q.Types = appendOnce(q.Types, r.Type)
					if isGroup != nil && isGroup(r.Type) {
						q.Groups = appendOnce(q.Groups, r.Type)
						if groupQueries[r.Type] == nil {
							groupQueries[r.Type] = map[string]bool{}
						}
						groupQueries[r.Type][id] = true
					}
				}
			}
		}
		if !hit {
			continue
		}
		if c := called[id]; c != nil {
			q.Calls, q.LastCalledAt, q.Callers = c.Calls, c.LastCalledAt, sortedKeys(callers[id])
		}
		if q.Callers == nil {
			q.Callers = []string{}
		}
		sort.Strings(q.Types)
		sort.Strings(q.Groups)
		out.SavedQueries = append(out.SavedQueries, q)
	}
	for _, a := range aff {
		if isGroup == nil || !isGroup(a.Type) {
			continue
		}
		if slices.ContainsFunc(out.Groups, func(g Group) bool { return g.Type == a.Type }) {
			continue
		}
		out.Groups = append(out.Groups, Group{Type: a.Type, Consumers: sortedKeys(groupReaders[a.Type]), SavedQueries: sortedKeys(groupQueries[a.Type])})
	}
	sort.Slice(out.Groups, func(i, j int) bool { return out.Groups[i].Type < out.Groups[j].Type })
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
