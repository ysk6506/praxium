package consumers

import "sort"

// Produced is what the definitions make: the object types, their attributes and the feeds that make them. It is the list the question "what does
// nobody read" is asked of.
type Produced struct {
	Types      []string
	Attributes []AttributeRef
	Feeds      []FeedRef
}

// AttributeRef names an attribute of a type.
type AttributeRef struct {
	Type      string `json:"object_type"`
	Attribute string `json:"attribute"`
}

// FeedRef is a feed with the type it makes and the attributes of it that it fills.
type FeedRef struct {
	ID         string   `json:"id"`
	ObjectType string   `json:"object_type"`
	ItemID     string   `json:"item_id,omitempty"`
	Attributes []string `json:"attributes"`
}

// Unread is what nobody read in the window: the types, the attributes of the types that were read, and the feeds whose type and attributes were all not
// read. A saved query that was called in the window reads what its text names (StaticReads).
//
// When the history was cut (History.Truncated) a use that is in no kept line may still have happened, so nothing is said to be unread: what no kept line
// read is Undetermined, a list of the same shape, and Unread holds nothing. A thing that a kept line read is read in either case.
type Unread struct {
	Types      []string       `json:"object_types"`
	Attributes []AttributeRef `json:"attributes"`
	Feeds      []FeedRef      `json:"feeds"`
	// Undetermined is what no kept line read when the history was cut, so that "nobody read it" is not known (empty when it was not cut).
	Undetermined Undetermined `json:"undetermined"`
}

// Undetermined is the part of the question of the unread that the history cannot answer: what no kept line read, when lines of the window are not kept.
type Undetermined struct {
	Types      []string       `json:"object_types"`
	Attributes []AttributeRef `json:"attributes"`
	Feeds      []FeedRef      `json:"feeds"`
}

// UnreadOf lists, from what the definitions make, what no use of the window read. A type is read when a caller read it or any attribute of it; an
// attribute when a caller read it. An attribute of a type that nobody read is not listed again: the type is.
func (h *History) UnreadOf(p Produced, queries QueryReads) Unread {
	typeRead, attrRead := h.readMarks(queries)
	out := h.unreadOf(p, typeRead, attrRead)
	if h.Truncated {
		// nothing is judged unread from a history that lost lines: what looks unread waits
		out.Undetermined = Undetermined{Types: out.Types, Attributes: out.Attributes, Feeds: out.Feeds}
		out.Types, out.Attributes, out.Feeds = []string{}, []AttributeRef{}, []FeedRef{}
	}
	return out
}

// unreadOf lists what no kept line read.
func (h *History) unreadOf(p Produced, typeRead map[string]bool, attrRead map[AttributeRef]bool) Unread {
	out := Unread{Types: []string{}, Attributes: []AttributeRef{}, Feeds: []FeedRef{},
		Undetermined: Undetermined{Types: []string{}, Attributes: []AttributeRef{}, Feeds: []FeedRef{}}}
	for _, t := range p.Types {
		if !typeRead[t] {
			out.Types = append(out.Types, t)
		}
	}
	for _, a := range p.Attributes {
		if typeRead[a.Type] && !attrRead[a] {
			out.Attributes = append(out.Attributes, a)
		}
	}
	for _, f := range p.Feeds {
		if !feedRead(f, typeRead, attrRead) {
			f.Attributes = append([]string{}, f.Attributes...)
			out.Feeds = append(out.Feeds, f)
		}
	}
	sort.Strings(out.Types)
	sort.Slice(out.Attributes, func(i, j int) bool {
		if out.Attributes[i].Type != out.Attributes[j].Type {
			return out.Attributes[i].Type < out.Attributes[j].Type
		}
		return out.Attributes[i].Attribute < out.Attributes[j].Attribute
	})
	sort.Slice(out.Feeds, func(i, j int) bool { return out.Feeds[i].ID < out.Feeds[j].ID })
	return out
}

// readMarks lists the types and the attributes that a use of the window read, a saved query by what its text names.
func (h *History) readMarks(queries QueryReads) (map[string]bool, map[AttributeRef]bool) {
	typeRead := map[string]bool{}
	attrRead := map[AttributeRef]bool{}
	mark := func(typ, attr string) {
		typeRead[typ] = true
		if attr != "" {
			attrRead[AttributeRef{typ, attr}] = true
		}
	}
	for _, u := range h.Uses() {
		switch u.Kind {
		case KindType:
			mark(u.Type, "")
		case KindAttribute:
			mark(u.Type, u.Attribute)
		case KindSavedQuery:
			for _, r := range queries[u.SavedQuery] {
				mark(r.Type, "")
				for _, a := range r.Attributes {
					mark(r.Type, a)
				}
			}
		}
	}
	return typeRead, attrRead
}

// feedRead says whether the type of a feed or one of the attributes it fills was read.
func feedRead(f FeedRef, typeRead map[string]bool, attrRead map[AttributeRef]bool) bool {
	if typeRead[f.ObjectType] {
		return true
	}
	for _, a := range f.Attributes {
		if attrRead[AttributeRef{f.ObjectType, a}] {
			return true
		}
	}
	return false
}
