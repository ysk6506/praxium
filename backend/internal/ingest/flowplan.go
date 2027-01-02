package ingest

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The plan of a run of the new ingestion flow (ADR-0129). A run receives one source, but its computation reads the records of every source
// of the KG, each by the mapping of its own source (the fourth step reads them all), so the plan the runner is given is the bundle of the
// plans of every source put to the KG, compiled once when the run starts and kept for the whole run. The starts of the steps are made from
// it here, in one place, so that every step of a run and every server that takes the run over is given the same.

// PlanBundle is the plans of the sources of a KG, by the number of the source (source_state.src_no), compiled for the new flow
// (CompileScale) with one model. DefinitionSet is the hash a run is opened with and is held to when it is taken over.
type PlanBundle struct {
	plans map[int64]*Plan
	srcs  []int64
	set   kernel.Hash
	// srcSet is the definition set of each source (SourceSet).
	srcSet map[int64]kernel.Hash
	places map[int64]int
	// uncollected are the sources the definitions have that the KG has not collected, with the types of the objects their feeds make (WithUncollected).
	uncollected map[string]map[int]bool
	// uncollectedWhy is why each of them is not collected (WaitNotYetIngested and the others).
	uncollectedWhy map[string]string
	// exceptions are the decisions of people about pairs of objects that the identification reads (WithExceptions).
	exceptions []IdentityException
	// decisionsKnown says the bundle was given the decisions, even when there are none.
	decisionsKnown bool
}

// ComputationRules is the number of the rules by which the computation of the new flow chooses what wins between the records (ADR-0148
// decision 12, ADR-0150). It is raised by a change that changes those rules. The marks of a source keep the number of the run it applied
// last apart from the hash of the definitions, and a run whose number is another one computes everything and is stopped by the service for
// a reason of its own (GuardRulesChanged), not for definitions_changed. 1 was the record opened last first and then the number of the
// source (ADR-0115); 2 is the order of the sources first (SourcePlaces) for the values and the identifiers (ADR-0150); 3 is the order of
// the sources for the records that make one link as well, where the source with the larger number was used before (ADR-0153); 4 is the
// order of the sources for the links that compete for an end held to one link as well, where the link the KG had kept the end whatever its
// source before (ADR-0160); 5 is that a row a rule filters out feeds nothing, so the objects only such rows held are closed and the values
// such rows gave are gone (ADR-0170). A source that has applied none is at 0.
const ComputationRules = 5

// sourcePlaces is the order of the sources of a KG (ADR-0148 decision 2), the one place it is made: the place of each source, by its number,
// from 0, by the rank of the source and then the bytes of its id. The numbers of the sources (the order they were put to the KG in) and
// the times their records were opened are not in it, so the same definitions give the same order. Every source has a place of its own: a
// bundle has no two sources of one id, and only for plans that have (none in a bundle) does the number decide.
func sourcePlaces(plans map[int64]*Plan) map[int64]int {
	type src struct {
		no   int64
		rank int
		id   string
	}
	all := make([]src, 0, len(plans))
	for no, p := range plans {
		s := src{no: no}
		if p != nil {
			s.rank, s.id = p.Source.Rank, p.Source.ID
		}
		all = append(all, s)
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		switch {
		case a.rank != b.rank:
			return a.rank < b.rank
		case a.id != b.id:
			return a.id < b.id
		}
		return a.no < b.no
	})
	out := make(map[int64]int, len(all))
	for i, s := range all {
		out[s.no] = i
	}
	return out
}

// NewPlanBundle makes the bundle of the plans. A bundle has a plan, every plan is compiled for the new flow, the plans are of one model and
// no two of them are of one source.
func NewPlanBundle(plans map[int64]*Plan) (*PlanBundle, error) {
	if len(plans) == 0 {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the plan of a run is the plans of the sources of the KG: it has none")
	}
	b := &PlanBundle{plans: make(map[int64]*Plan, len(plans))}
	for src := range plans {
		b.srcs = append(b.srcs, src)
	}
	sort.Slice(b.srcs, func(i, j int) bool { return b.srcs[i] < b.srcs[j] })
	ids := map[string]bool{}
	views := make(map[int64]sourceView, len(plans))
	for _, src := range b.srcs {
		p := plans[src]
		switch {
		case p == nil || p.reg == nil || !p.contexts:
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "the plan of the source %d is not one compiled for the new flow", src)
		case p.reg.Hash() != plans[b.srcs[0]].reg.Hash():
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "the plans of the sources of a KG are of two models")
		case ids[p.Source.ID]:
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "two plans are of the source %q", p.Source.ID)
		}
		ids[p.Source.ID] = true
		b.plans[src] = p
		text, err := computationView(src, p)
		if err != nil {
			return nil, err
		}
		v := sourceView{text: text}
		v.types, v.links = usesOf(p)
		views[src] = v
	}
	// definitions that were read from JSON are always written as JSON again; the set of the bundle is made as it always was (labels
	// included), so that what a program before ADR-0235 applied compares with it (the sets of the sources leave the labels out)
	type entry struct {
		Src     int64   `json:"src"`
		Source  Source  `json:"source"`
		Mapping Mapping `json:"mapping"`
	}
	var entries []entry
	for _, src := range b.srcs {
		entries = append(entries, entry{Src: src, Source: plans[src].Source, Mapping: plans[src].Mapping})
	}
	text, _ := json.Marshal(struct {
		Model   string  `json:"model"`
		Sources []entry `json:"sources"`
	}{Model: plans[b.srcs[0]].reg.Hash().String(), Sources: entries})
	b.set = kernel.HashBytes(text)
	var err error
	if b.srcSet, err = sourceSets(b.srcs, plans, views); err != nil {
		return nil, err
	}
	b.places = sourcePlaces(b.plans)
	return b, nil
}

// SourcePlaces is the order of the sources of the bundle: the place of each source by its number, from 0 (the first wins). The values, the
// identifiers and the links of the computation are ordered by it (ADR-0148 decision 2). The map is a copy.
func (b *PlanBundle) SourcePlaces() map[int64]int {
	out := make(map[int64]int, len(b.places))
	for no, at := range b.places {
		out[no] = at
	}
	return out
}

// NewPlanBundleByID makes the bundle of plans compiled by the id of their source (as the definitions of a KG are compiled together), with
// the number each source was put to the KG with. Every plan has a number and every number a plan. It compiles nothing.
func NewPlanBundleByID(plans map[string]*Plan, srcNos map[string]int64) (*PlanBundle, error) {
	if len(plans) != len(srcNos) {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "%d plans are given with %d numbers of sources", len(plans), len(srcNos))
	}
	bySrc := make(map[int64]*Plan, len(plans))
	for id, p := range plans {
		no, ok := srcNos[id]
		if !ok || bySrc[no] != nil || p == nil || p.Source.ID != id {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "the plan of the source %q has no number of its own, or is not of that source", id)
		}
		bySrc[no] = p
	}
	return NewPlanBundle(bySrc)
}

// DefinitionSet is the hash of the definitions of the bundle: the model, and for every source its number, its definition and its mapping.
// A run is opened with it and held to it; which sources compute everything after a change is told by the set of each source (SourceSet,
// ADR-0235), unless the source has none applied yet that is kept.
func (b *PlanBundle) DefinitionSet() kernel.Hash { return b.set }

// Plan is the plan of a source.
func (b *PlanBundle) Plan(src int64) (*Plan, bool) {
	p, ok := b.plans[src]
	return p, ok
}

// FlowSizes are the sizes of the units of the steps of a run. A zero value is the step's default.
type FlowSizes struct {
	RawDiffRows    int
	IdentifyRows   int
	ExpandRows     int
	RecomputeLines int
	ObjectMax      int
	LinkLines      int
	IsolateLines   int
	DiffRows       int
	ChunkRows      int
	SettleRows     int
	// VolatileLimit is how many staged volatile values one interval writes.
	VolatileLimit int
}

// DefaultVolatileLimit is how many staged volatile values one interval of the eighth step writes.
const DefaultVolatileLimit = 10_000

// RunTimeText is the time of a run as the fourth step writes it as the time the values were seen: in UTC, to the second, ending in Z.
func RunTimeText(at time.Time) string { return at.UTC().Truncate(time.Second).Format(time.RFC3339) }

// rawDiffStart is the start of the comparison of the run's source: the time of the run, and for every dataset whether a record that is
// not shown any more is retired (the deletion rule absent_in_full).
func (b *PlanBundle) rawDiffStart(src int64, at time.Time, z FlowSizes) RawDiffStart {
	st := RawDiffStart{Now: at, BucketRows: z.RawDiffRows}
	for _, d := range b.plans[src].Source.Datasets {
		st.Datasets = append(st.Datasets, RawDiffDataset{Dataset: d.ID, Retire: d.Deletion == DeletionAbsentInFull})
	}
	return st
}

// identifyStart is the start of the identification: the feeds of every source and the numbers of the schemes, of everything when full.
func (b *PlanBundle) identifyStart(z FlowSizes, full bool) IdentifyStart {
	st := IdentifyStart{Full: full, Feeds: IdentifyFeedsOf(b.plans), Schemes: b.first().SchemeNumbers(), BucketRows: z.IdentifyRows, Exceptions: b.exceptions, DecisionsKnown: b.decisionsKnown, PropertyNames: b.decidedProperties()}
	if !full {
		st.KeyLinks, st.Waiting = keyLinksOf(b.plans), b.WaitingRefs()
	}
	return st
}

// decidedProperties names the values of the types the decisions are about, by "typeNo.attrNo".
func (b *PlanBundle) decidedProperties() map[string]string {
	types := map[int]bool{}
	for _, x := range b.exceptions {
		types[x.TypeNo] = true
	}
	if len(types) == 0 {
		return nil
	}
	reg, out := b.first().reg, map[string]string{}
	for _, t := range reg.ObjectTypes() {
		if !types[t.TypeNo] {
			continue
		}
		for _, p := range reg.EffectiveProperties(t.ID) {
			out[strconv.Itoa(t.TypeNo)+"."+strconv.Itoa(p.AttrNo)] = p.Name
		}
		for ord, k := range reg.IdentityKeys(t.ID) {
			out[strconv.Itoa(t.TypeNo)+".k"+strconv.Itoa(ord)] = identityKeyName(reg, k)
		}
	}
	return out
}

// identityKeyName names an identity key of the model: its identifier scheme, or its properties.
func identityKeyName(reg *model.Registry, k model.IdentityKey) string {
	if s, ok := reg.IdentifierScheme(k.Scheme); ok {
		return s.Name
	}
	var parts []string
	for _, c := range k.Components {
		if p, ok := reg.Property(c.Property); ok {
			parts = append(parts, p.Property.Name)
		}
	}
	return strings.Join(parts, "+")
}

// keyLinksOf is the link definitions of the plans that find their end by a key of the To side, by source (IdentifyStart.KeyLinks): the ones of
// the mapping, numbered before the ones the contexts declare (recomputeLinkDefs).
func keyLinksOf(plans map[int64]*Plan) []KeyLinks {
	var out []KeyLinks
	for src, p := range plans {
		if len(p.links) > 0 {
			out = append(out, KeyLinks{SrcNo: src, Defs: len(p.links)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SrcNo < out[j].SrcNo })
	return out
}

// expandStart is the start of the expansion, of everything when full.
func (b *PlanBundle) expandStart(z FlowSizes, full bool) ExpandStart {
	return ExpandStart{Full: full, Rows: z.ExpandRows, Cards: b.first().ExpandCards(), Feeds: ExpandFeedsOf(b.plans)}
}

// closedOf is the objects the difference of a run closes, by type, the types named by the model of the bundle.
func (b *PlanBundle) closedOf(d DiffCounts) []GuardClosed {
	var out []GuardClosed
	for _, x := range d.Tally {
		if x.Kind == DiffObject && x.Change == DiffRetired && x.Rows > 0 {
			out = append(out, GuardClosed{TypeNo: x.TypeNo, Type: reportTypeName(b.first().reg, x.Kind, x.TypeNo), Rows: x.Rows})
		}
	}
	return out
}

// recomputeStart is the start of the computation of the objects, with the time of the run as the time the values were seen.
func (b *PlanBundle) recomputeStart(at time.Time, z FlowSizes) RecomputeStart {
	return RecomputeStart{Lines: z.RecomputeLines, ObjectMax: z.ObjectMax, Seen: RunTimeText(at), Schemes: b.first().SchemeNumbers()}
}

// linksStart is the start of the computation of the links: the definitions carry the order of the sources of the bundle (SourcePlaces).
func (b *PlanBundle) linksStart(z FlowSizes) RecomputeLinksStart {
	return RecomputeLinksStart{Lines: z.LinkLines, Defs: recomputeLinkDefs(b.plans, b.places)}
}

// isolateStart is the start of the fifth step.
func (b *PlanBundle) isolateStart(z FlowSizes) IsolateStart {
	return IsolateStart{Lines: z.IsolateLines, Cards: IsolateCardsOf(b.plans)}
}

// diffStart is the start of the difference.
func (b *PlanBundle) diffStart(z FlowSizes) DiffStart {
	reg := b.first().reg
	return DiffStart{Rows: z.DiffRows, ChunkRows: z.ChunkRows, Keys: keptKeys(reg), Placeholders: reg.Placeholders()}
}

// settleStart is the start of the cleaning of the run's source.
func (b *PlanBundle) settleStart(src int64, z FlowSizes) SettleStart {
	return SettleStart{Rows: z.SettleRows, Feeds: SettleFeedsOf(b.plans[src])}
}

// makers are what Go does for the steps, made of the bundle for one run: the keys, the objects, the links and the isolation.
type flowMakers struct {
	keys    *PlanKeys
	objects *ObjectComputer
	links   *LinkComputer
	iso     *IsolationMaker
}

// makers makes them, with the hasher of the contents of the KG and the start of the computation of the objects.
func (b *PlanBundle) makers(hasher *graph.ContentHasher, start RecomputeStart) flowMakers {
	return flowMakers{keys: NewPlanKeys(b.plans), objects: NewObjectComputer(b.plans, hasher, start), links: newLinkComputer(b.plans, b.places, hasher),
		iso: NewIsolationMaker(b.first().reg)}
}

// hasher is the hasher of the contents of a KG of the model of the bundle.
func (b *PlanBundle) hasher(keys graph.KeyProvider, kg graph.KGID) *graph.ContentHasher {
	return graph.NewContentHasher(b.first().reg, keys, kg)
}

func (b *PlanBundle) first() *Plan { return b.plans[b.srcs[0]] }
