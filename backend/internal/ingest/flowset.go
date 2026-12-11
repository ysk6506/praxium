package ingest

import (
	"encoding/json"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The definition sets of a bundle (ADR-0235). A run computes by the plans of every source of its KG, but what it computes for the records
// of one source depends on the definitions of that source and of the sources that can touch the same objects, not on the others. So each
// source has a set of its own (SourceSet): the hash of what its computation reads, which is its own definition and mapping, the part of
// the model they use, and the definition and mapping of every other source that uses a type or a link type of that part. A source whose
// set is the one it applied last computes only what changed; a source whose set changed computes everything (ADR-0130 decision 5). The set
// of the whole bundle (DefinitionSet) is made of the same views, and stays what a run is opened with and held to.

// sourceView is one source as the computation reads it: its number, its definition and its mapping without what the computation does not
// read, and what it uses of the model.
type sourceView struct {
	text  json.RawMessage
	types []string
	links []string
}

// computationView is the text of a source of a plan without what no computation reads, so that a change of it is not a change of the
// definitions: the names (of the source and of its datasets), the notes of the columns, where and when the source is read and by whom it is
// let in (the connection, the schedule, the windows, the push, the webhooks, the Kafka block), whether it is stopped, the version of the
// document, and the id, the version and the sample tests of the mapping. Anything else is in it: a field that is added is in until it is
// decided that it is not.
func computationView(src int64, p *Plan) (json.RawMessage, error) {
	var s Source
	var m Mapping
	if err := copyJSON(p.Source, &s); err != nil {
		return nil, err
	}
	if err := copyJSON(p.Mapping, &m); err != nil {
		return nil, err
	}
	s.Version, s.Name, s.Connection, s.Disabled, s.Schedule, s.Push, s.Webhooks, s.Windows, s.Kafka = nil, "", nil, false, nil, nil, nil, nil, nil
	for i := range s.Datasets {
		s.Datasets[i].Name = ""
		for j := range s.Datasets[i].Columns {
			s.Datasets[i].Columns[j].Note = ""
		}
	}
	m.Version, m.ID, m.Tests = nil, "", nil
	return json.Marshal(struct {
		Src     int64   `json:"src"`
		Source  Source  `json:"source"`
		Mapping Mapping `json:"mapping"`
	}{src, s, m})
}

func copyJSON(from, to any) error {
	data, err := json.Marshal(from)
	if err != nil {
		return kernel.Wrap(kernel.CodeInternal, err, "read a definition")
	}
	return json.Unmarshal(data, to)
}

// usesOf are the types and the link types of the model a plan reads: the object types of its feeds and the link types of its link
// definitions, by id, in order.
func usesOf(p *Plan) (types, links []string) {
	seen := map[string]bool{}
	for _, f := range p.feeds {
		if id := f.typ.ID.String(); id != "" && !seen["t"+id] {
			seen["t"+id] = true
			types = append(types, id)
		}
	}
	for _, l := range p.links {
		if id := l.lt.ID.String(); id != "" && !seen["l"+id] {
			seen["l"+id] = true
			links = append(links, id)
		}
	}
	sort.Strings(types)
	sort.Strings(links)
	return types, links
}

// sourceSets makes the set of each source: see the top of the file. A source is of another's concern when one of its types or link types is
// in the slice of the model that other uses.
func sourceSets(srcs []int64, plans map[int64]*Plan, views map[int64]sourceView) (map[int64]kernel.Hash, error) {
	reg := plans[srcs[0]].reg
	out := make(map[int64]kernel.Hash, len(srcs))
	for _, src := range srcs {
		v := views[src]
		slice, err := reg.Slice(v.types, v.links)
		if err != nil {
			return nil, kernel.Wrap(kernel.CodeInternal, err, "hash the model a source uses")
		}
		var others []json.RawMessage
		for _, other := range srcs {
			if other != src && concerns(slice.Types, slice.Links, views[other]) {
				others = append(others, views[other].text)
			}
		}
		text, _ := json.Marshal(struct {
			Model  string            `json:"model"`
			Own    json.RawMessage   `json:"own"`
			Others []json.RawMessage `json:"others"`
		}{slice.Hash.String(), v.text, others})
		out[src] = kernel.HashBytes(text)
	}
	return out, nil
}

// concerns says whether a source uses a type or a link type of the slice.
func concerns(types, links map[string]bool, v sourceView) bool {
	for _, id := range v.types {
		if types[id] {
			return true
		}
	}
	for _, id := range v.links {
		if links[id] {
			return true
		}
	}
	return false
}

// SourceSet is the definition set of the source numbered src (see the top of flowset.go): the hash a run of that source is told apart by.
// It is not the zero hash for a source of the bundle; a source it does not have gives the set of the bundle.
func (b *PlanBundle) SourceSet(src int64) kernel.Hash {
	if h, ok := b.srcSet[src]; ok {
		return h
	}
	return b.set
}

// SourceSetOf is the set of the source with the id given, and whether the bundle has it.
func (b *PlanBundle) SourceSetOf(id string) (kernel.Hash, bool) {
	for src, p := range b.plans {
		if p.Source.ID == id {
			return b.srcSet[src], true
		}
	}
	return kernel.Hash{}, false
}
