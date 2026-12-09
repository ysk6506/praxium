package ingest

import (
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// A mapping that reads the datasets of several sources (REQ-478, ADR-0205). A feed, a refinement, a join or a union names a dataset of another
// source as <source id>.<dataset id>; the dot is the one character an id never has (ADR-0075). The plans the run reads by stay the plans of one
// source, because a record is (source, dataset, key) and the run of a source owns its records: a mapping is cut into the part each source's
// records are read by (a slice), each part is compiled with the source that owns the datasets it reads, and the slices of one source, whichever
// mappings they come of, are put together into the one plan of the source when a run begins (MergePlansBySource). Nothing below the plan knows
// that a mapping read two sources.

// SplitDatasetRef cuts a reference to a dataset into the source and the dataset: "a.b" is the dataset b of the source a, and a name with no
// dot is a dataset (or refinement) with no source named, which is the dataset of the source the mapping is paired with.
func SplitDatasetRef(ref string) (source, dataset string, qualified bool) {
	if i := strings.IndexByte(ref, '.'); i >= 0 {
		return ref[:i], ref[i+1:], true
	}
	return "", ref, false
}

var (
	ecSetRefSyntax    = regSet("mapping.dataset.reference_invalid", kernel.CodeInvalidValue, "mapping", "A dataset reference of another source is not written <source id>.<dataset id> with an id on each side.", "ref,reason")
	ecSetRefSource    = regSet("mapping.dataset.source_unknown", kernel.CodeInvalidValue, "mapping", "A dataset reference names a source the definition set does not have.", "ref,source,sources")
	ecSetRefDataset   = regSet("mapping.dataset.not_in_source", kernel.CodeInvalidValue, "mapping", "A dataset reference names a dataset the source does not define.", "ref,source,dataset,datasets")
	ecSetRefBare      = regSet("mapping.dataset.source_needed", kernel.CodeInvalidValue, "mapping", "A mapping that reads no dataset of a source of its own names a dataset or refinement that is not one of its refinements; write <source id>.<dataset id>.", "ref")
	ecSetAcrossInputs = regSet("mapping.refinement.across_sources", kernel.CodeInvalidValue, "mapping", "The inputs of a join or a union read datasets of different sources; a derived dataset is made of the datasets of one source.", "refinement,sources")
	ecSetAcrossLink   = regSet("mapping.link.across_sources", kernel.CodeInvalidValue, "mapping", "A link definition joins feeds that read datasets of different sources; a link is made of the rows of one source, and a feed that finds the other end by its identity reaches the objects other sources made.", "link,from_source,to_source")
	ecSetAcrossTests  = regSet("mapping.tests.across_sources", kernel.CodeInvalidValue, "mapping", "A mapping that reads datasets of several sources has tests of its own; the sample tests of a mapping are run against the datasets of one source.", "mapping,sources")
)

// hasQualified tells whether a mapping names a dataset of another source anywhere it can read one.
func hasQualified(m Mapping) bool {
	q := func(s string) bool { return strings.Contains(s, ".") }
	for _, f := range m.Feeds {
		if q(f.Dataset) {
			return true
		}
	}
	for _, r := range m.Refinements {
		if q(r.Input) {
			return true
		}
		for _, op := range r.Ops {
			if q(op.With) || slices.ContainsFunc(op.Inputs, q) {
				return true
			}
		}
	}
	return false
}

// mappingSlice is the part of a mapping that the records of one source are read by: the refinements, feeds and link definitions whose rows are
// of the datasets of the source, with the names of the datasets as the source has them, and the places each one had in the mapping as it was written.
type mappingSlice struct {
	owner   string
	mapping Mapping
	feedAt  []int
	refAt   []int
	linkAt  []int
}

// splitter cuts one mapping into its slices.
type splitter struct {
	c       *collector
	m       Mapping
	home    string
	byID    map[string]Source
	owner   map[string]string // the source of each refinement (by id) made so far; "" for one that is wrong
	feedOwn map[string]string
}

// resolve says which source a name of a dataset or refinement is read from, and the name the source has for it. A wrong name is told once
// (ok is false and no later check tells it again).
func (s *splitter) resolve(at, ref string) (source, local string, ok bool) {
	if src, ds, q := SplitDatasetRef(ref); q {
		switch {
		case IDProblem(src) != "":
			s.c.add(ecSetRefSyntax, at, Params{"ref": clip(ref, idClipAt), "reason": "the source id " + IDProblem(src)}, "%q is not <source id>.<dataset id>: the source id %s", clip(ref, idClipAt), IDProblem(src))
			return "", "", false
		case IDProblem(ds) != "":
			s.c.add(ecSetRefSyntax, at, Params{"ref": clip(ref, idClipAt), "reason": "the dataset id " + IDProblem(ds)}, "%q is not <source id>.<dataset id>: the dataset id %s", clip(ref, idClipAt), IDProblem(ds))
			return "", "", false
		}
		source, found := s.byID[src]
		if !found {
			names := make([]string, 0, len(s.byID))
			for id := range s.byID {
				names = append(names, id)
			}
			sort.Strings(names)
			s.c.add(ecSetRefSource, at, Params{"ref": ref, "source": src, "sources": names}, "%q names the source %q, which the definition set does not have; its sources are: %s", ref, src, strings.Join(names, ", "))
			return "", "", false
		}
		if !slices.ContainsFunc(source.Datasets, func(d Dataset) bool { return d.ID == ds }) {
			var names []string
			for _, d := range source.Datasets {
				names = append(names, d.ID)
			}
			s.c.add(ecSetRefDataset, at, Params{"ref": ref, "source": src, "dataset": ds, "datasets": nonNil(names)}, "%q: the source %s has no dataset %q; its datasets are: %s", ref, src, ds, strings.Join(names, ", "))
			return "", "", false
		}
		return src, ds, true
	}
	if o, isRef := s.owner[ref]; isRef {
		return o, ref, o != ""
	}
	if s.home == "" {
		s.c.add(ecSetRefBare, at, Params{"ref": ref}, "%q is no refinement of the mapping, and the mapping has no source of its own to take a dataset of: write <source id>.<dataset id>", ref)
		return "", "", false
	}
	return s.home, ref, true
}

// slices cuts the mapping. It says false when a mistake was told. The slices come in the order of the ids of their sources.
func (s *splitter) split() ([]*mappingSlice, bool) {
	bySrc := map[string]*mappingSlice{}
	at := func(src string) *mappingSlice {
		if bySrc[src] == nil {
			bySrc[src] = &mappingSlice{owner: src, mapping: Mapping{Version: s.m.Version, ID: s.m.ID}}
		}
		return bySrc[src]
	}
	before := s.c.count()
	s.owner, s.feedOwn = map[string]string{}, map[string]string{}
	for i, r := range s.m.Refinements {
		src, local, ok := s.resolve(ptr("refinements", i, "input"), r.Input)
		if !ok {
			s.owner[r.ID] = ""
			continue
		}
		r.Input = local
		if len(r.Ops) > 0 && IsRowOp(r.Ops[0].Op) {
			r.Ops = slices.Clone(r.Ops)
			op := r.Ops[0]
			if op.With != "" {
				w, wl, wok := s.resolve(ptr("refinements", i, "ops", 0, "with"), op.With)
				if !wok {
					s.owner[r.ID] = ""
					continue
				}
				if w != src {
					s.c.add(ecSetAcrossInputs, ptr("refinements", i, "ops", 0, "with"), Params{"refinement": r.ID, "sources": []string{src, w}},
						"refinement %s joins %q of the source %s with %q of the source %s; a derived dataset is made of the datasets of one source", r.ID, r.Input, src, wl, w)
					s.owner[r.ID] = ""
					continue
				}
				op.With = wl
			}
			if len(op.Inputs) > 0 {
				op.Inputs = slices.Clone(op.Inputs)
				failed := false
				for k, in := range op.Inputs {
					w, wl, wok := s.resolve(ptr("refinements", i, "ops", 0, "inputs", k), in)
					switch {
					case !wok:
						failed = true
					case w != src:
						s.c.add(ecSetAcrossInputs, ptr("refinements", i, "ops", 0, "inputs", k), Params{"refinement": r.ID, "sources": []string{src, w}},
							"refinement %s puts %q of the source %s after %q of the source %s; a derived dataset is made of the datasets of one source", r.ID, wl, w, r.Input, src)
						failed = true
					default:
						op.Inputs[k] = wl
					}
				}
				if failed {
					s.owner[r.ID] = ""
					continue
				}
			}
			r.Ops[0] = op
		}
		s.owner[r.ID] = src
		sl := at(src)
		sl.mapping.Refinements, sl.refAt = append(sl.mapping.Refinements, r), append(sl.refAt, i)
	}
	for i, f := range s.m.Feeds {
		src, local, ok := s.resolve(ptr("feeds", i, "dataset"), f.Dataset)
		if !ok {
			continue
		}
		f.Dataset = local
		s.feedOwn[f.ID] = src
		sl := at(src)
		sl.mapping.Feeds, sl.feedAt = append(sl.mapping.Feeds, f), append(sl.feedAt, i)
	}
	// the source whose rows a link definition is made of: the one its feeds read. A link whose feeds are told wrong or unknown goes with the first slice,
	// so that the compile of that slice tells what is wrong with it (the link is never left out without a word).
	const unplaced = "\x00"
	linkOwn := make([]string, len(s.m.Links))
	for i, l := range s.m.Links {
		from, fromOK := s.feedOwn[l.From.Feed]
		to, toOK := s.feedOwn[l.To.Feed]
		switch {
		case fromOK && toOK && from != to:
			s.c.add(ecSetAcrossLink, ptr("links", i, "to", "feed"), Params{"link": l.ID, "from_source": from, "to_source": to},
				"link definition %s goes from feed %s (rows of the source %s) to feed %s (rows of the source %s); a link is made of the rows of one source. To link to an object another source made, give the feed of this source an identity that finds it", l.ID, l.From.Feed, from, l.To.Feed, to)
			linkOwn[i] = ""
		case fromOK:
			linkOwn[i] = from
		case toOK:
			linkOwn[i] = to
		default:
			linkOwn[i] = unplaced
		}
	}
	for i, l := range s.m.Links {
		via := slices.IndexFunc(s.m.Links, func(x LinkDef) bool { return l.Via != "" && x.ID == l.Via })
		if via >= 0 && linkOwn[i] != "" && linkOwn[via] != "" && linkOwn[i] != unplaced && linkOwn[via] != unplaced && linkOwn[via] != linkOwn[i] {
			s.c.add(ecSetAcrossLink, ptr("links", i, "via"), Params{"link": l.ID, "from_source": linkOwn[i], "to_source": linkOwn[via]},
				"link definition %s follows %s, whose rows are of the source %s and not of the source %s; a link is made of the rows of one source", l.ID, l.Via, linkOwn[via], linkOwn[i])
			linkOwn[i] = ""
		}
	}
	for i, l := range s.m.Links {
		owner := linkOwn[i]
		switch {
		case owner == "":
			continue
		case owner == unplaced && len(bySrc) > 0:
			owner = slices.Sorted(maps.Keys(bySrc))[0]
		case owner == unplaced:
			continue
		}
		sl := at(owner)
		sl.mapping.Links, sl.linkAt = append(sl.mapping.Links, l), append(sl.linkAt, i)
	}
	if s.c.count() > before {
		return nil, false
	}
	out := make([]*mappingSlice, 0, len(bySrc))
	for _, src := range slices.Sorted(maps.Keys(bySrc)) {
		out = append(out, bySrc[src])
	}
	if len(s.m.Tests) > 0 && len(out) > 1 {
		names := make([]string, 0, len(out))
		for _, sl := range out {
			names = append(names, sl.owner)
		}
		s.c.add(ecSetAcrossTests, ptr("tests"), Params{"mapping": s.m.ID, "sources": names},
			"mapping %s reads the sources %s and has tests; a sample test is run against the datasets of one source, so give each mapping that has tests one source", s.m.ID, strings.Join(names, ", "))
		return nil, false
	}
	if len(out) == 1 {
		out[0].mapping.Tests = s.m.Tests
	}
	return out, true
}

// compileSlices compiles the slices of a mapping that names datasets of other sources, each with the source that owns what it reads, and gives
// the plans in the order of the sources. A slice with no feed has nothing to run (a refinement only a feed reads): it is left out.
func compileSlices(reg *model.Registry, c *setCollector, mc *collector, m Mapping, sources []Source, owners map[string][]string) []*Plan {
	byID := make(map[string]Source, len(sources))
	for _, s := range sources {
		byID[s.ID] = s
	}
	if len(m.Feeds) == 0 {
		mc.add(ecMapNoFeeds, ptr("feeds"), nil, "the mapping has no feed")
		return nil
	}
	sp := &splitter{c: mc, m: m, byID: byID}
	if len(datasetsRead(m)) > 0 {
		src, ok := pairSource(mc, m, sources, owners)
		if !ok {
			return nil
		}
		sp.home = src.ID
	} else if _, ok := byID[m.ID]; ok && m.ID != "" {
		sp.home = m.ID
	}
	slicesOf, ok := sp.split()
	if !ok {
		return nil
	}
	var plans []*Plan
	for _, sl := range slicesOf {
		if len(sl.mapping.Feeds) == 0 {
			continue
		}
		p, err := CompileScale(reg, byID[sl.owner], sl.mapping)
		if err != nil {
			de := err.(*DefinitionErrors)
			list := make([]DefinitionError, len(de.List))
			for i, e := range de.List {
				e.Pointer = sl.placeInMapping(e.Pointer)
				list[i] = e
			}
			c.take(m.ID, list, de.Omitted)
			continue
		}
		plans = append(plans, p)
	}
	return plans
}

// placeInMapping gives the pointer an error of the slice has as the pointer into the mapping as it was written: the place of a feed, refinement or
// link definition in the slice is the place it had in the mapping.
func (sl *mappingSlice) placeInMapping(pointer string) string {
	parts := strings.Split(pointer, "/")
	if len(parts) < 3 {
		return pointer
	}
	var at []int
	switch parts[1] {
	case "feeds":
		at = sl.feedAt
	case "refinements":
		at = sl.refAt
	case "links":
		at = sl.linkAt
	default:
		return pointer
	}
	n, err := strconv.Atoi(parts[2])
	if err != nil || n < 0 || n >= len(at) {
		return pointer
	}
	parts[2] = strconv.Itoa(at[n])
	return strings.Join(parts, "/")
}

// MergePlansBySource puts the plans of one source into one plan. The computation of a run reads the records of a source by one plan of the source
// (its feeds are numbered in it, and the records keep those numbers), so the slices of the mappings that read the same source are compiled together
// again, in the order of the ids of their mappings; a source with one plan is left as it is. The merged plan is of the first mapping's id.
func MergePlansBySource(reg *model.Registry, plans []*Plan) ([]*Plan, error) {
	groups := map[string][]*Plan{}
	var order []string
	for _, p := range plans {
		if _, seen := groups[p.Source.ID]; !seen {
			order = append(order, p.Source.ID)
		}
		groups[p.Source.ID] = append(groups[p.Source.ID], p)
	}
	out := make([]*Plan, 0, len(order))
	for _, id := range order {
		g := groups[id]
		if len(g) == 1 {
			out = append(out, g[0])
			continue
		}
		g = slices.Clone(g)
		sort.SliceStable(g, func(i, j int) bool { return g[i].Mapping.ID < g[j].Mapping.ID })
		merged := Mapping{Version: g[0].Mapping.Version, ID: g[0].Mapping.ID}
		for _, p := range g {
			merged.Refinements = append(merged.Refinements, p.Mapping.Refinements...)
			merged.Feeds = append(merged.Feeds, p.Mapping.Feeds...)
			merged.Links = append(merged.Links, p.Mapping.Links...)
		}
		p, err := CompileScale(reg, g[0].source0, merged)
		if err != nil {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "the mappings that read the source %q do not compile together: %v", id, err)
		}
		out = append(out, p)
	}
	return out, nil
}
