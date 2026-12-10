package proposalcheck

import (
	"context"
	"reflect"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The candidate KG (REQ-219, REQ-220, ADR-0195): what the KG would hold if the definitions of a proposal were its definitions, computed from the records the
// KG keeps and from nothing else. No source is read again, no secret is opened, nothing is written to the KG or to the database: the records are read in a
// read-only transaction, and the plans of the head and of the candidate each make their keys and link ends from them in the memory of the process. So it is isolated
// by construction, and bounded: a size for each dataset and for the whole, a time, and a sample when a dataset has more records than its share.
//
// What it tells is what the rows make: the objects (the distinct first keys the feeds give, by object type), the objects whose attribute values differ (a hash of the
// values each feed gives from the row of an object, ADR-0208) and the links (the from ends that find their to end). The values are those the feeds give, one feed at a
// time: how the feeds that give one attribute rank against each other, the merge with what the KG holds and the objects another source makes of the same key are not
// told, and the dry run keeps the static grade for those (Unchecked). The values of the attributes that are volatile are left out, for they change with every run.

// Records is where a candidate reads the records a KG keeps.
type Records interface {
	// StoredRecords gives at most limit records of a dataset of a source (a sample when there are more) and how many there are.
	StoredRecords(ctx context.Context, source, dataset string, limit int) (ingest.StoredRecords, error)
}

// CandidateLimits are the sizes a candidate is computed within. The values are assumptions until they are measured (defaults.md).
type CandidateLimits struct {
	// RowsPerDataset is the most records of one dataset that are taken; a dataset with more is sampled.
	RowsPerDataset int
	// RowsTotal is the most records of all the datasets; the share of each dataset is lowered to fit.
	RowsTotal int
	// Timeout is how long the computation may take; after it the candidate is not computed.
	Timeout time.Duration
}

// DefaultCandidateLimits are the limits a zero CandidateLimits takes.
var DefaultCandidateLimits = CandidateLimits{RowsPerDataset: 50000, RowsTotal: 400000, Timeout: 20 * time.Second}

func (l CandidateLimits) withDefaults() CandidateLimits {
	if l.RowsPerDataset <= 0 {
		l.RowsPerDataset = DefaultCandidateLimits.RowsPerDataset
	}
	if l.RowsTotal <= 0 {
		l.RowsTotal = DefaultCandidateLimits.RowsTotal
	}
	if l.Timeout <= 0 {
		l.Timeout = DefaultCandidateLimits.Timeout
	}
	return l
}

// The reasons a candidate was not computed, and what it left out.
const (
	// ReasonNoRecords: the server keeps no records to compute from (a store that is not PostgreSQL).
	ReasonNoRecords = "no_stored_records"
	// ReasonTimeLimit: the time ran out.
	ReasonTimeLimit = "time_limit"
	// ReasonReadFailed: the records could not be read.
	ReasonReadFailed = "read_failed"
	// ReasonDoesNotCompile: the definitions of the head, or of the set the change makes, do not compile, so there are no plans to compute with.
	ReasonDoesNotCompile = "does_not_compile"
	// ReasonNoSource: the plans have no source that the KG keeps records of.
	ReasonNoSource = "no_source_with_records"
	// IncompleteNewSource: the source is new, so the KG has no record of it yet.
	IncompleteNewSource = "new_source"
	// IncompleteDeclaration: the declaration of a dataset changed, so its records are received again before they can be read as the new declaration says.
	IncompleteDeclaration = "declaration_changed"
	// IncompleteNoRecords: the KG keeps no record of the dataset.
	IncompleteNoRecords = "no_records"
	// UncheckedValues: the values of the attributes are not computed. A candidate that was computed leaves it out (it tells the objects whose values change);
	// a candidate that was not computed has it.
	UncheckedValues = "attribute_values"
	// UncheckedRanking: the values are those of each feed alone; how the feeds that give an attribute rank is not computed.
	UncheckedRanking = "attribute_ranking"
)

// DatasetUse says how much of a dataset a candidate used.
type DatasetUse struct {
	Source  string `json:"source"`
	Dataset string `json:"dataset"`
	// Stored is how many records the KG keeps; Used how many were computed from. Sampled says Used is less than Stored.
	Stored  int64 `json:"stored"`
	Used    int   `json:"used"`
	Sampled bool  `json:"sampled"`
}

// Incomplete is a source of the candidate that was not computed, and why. Its objects are taken to be what they are now.
type Incomplete struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
	// Datasets are the datasets the reason is about (empty for the whole source).
	Datasets []string `json:"datasets,omitempty"`
}

// TypeDelta is what a candidate makes of one object type or link type against what the head makes. The numbers are estimates when the candidate is Sampled.
type TypeDelta struct {
	Type    string `json:"type"`
	Base    int64  `json:"base"`
	Next    int64  `json:"next"`
	Added   int64  `json:"added"`
	Removed int64  `json:"removed"`
	// Modified is the objects both sides make whose attribute values differ (objects only; zero for a link type).
	Modified int64 `json:"modified"`
}

// Candidate is the summary of the difference between the KG of the head and the candidate KG.
type Candidate struct {
	// Computed is false when the candidate was not computed; Reason says why.
	Computed bool   `json:"computed"`
	Reason   string `json:"reason,omitempty"`
	// Sampled says that some dataset was a sample, so the numbers are estimates.
	Sampled     bool         `json:"sampled"`
	Datasets    []DatasetUse `json:"datasets"`
	Incomplete  []Incomplete `json:"incomplete"`
	Objects     []TypeDelta  `json:"objects"`
	Links       []TypeDelta  `json:"links"`
	ObjectsBase int64        `json:"objects_base"`
	ObjectsNext int64        `json:"objects_next"`
	LinksBase   int64        `json:"links_base"`
	LinksNext   int64        `json:"links_next"`
	// Changed says that an object or a link is added or removed, or that the values of an object differ.
	Changed   bool     `json:"changed"`
	Unchecked []string `json:"unchecked"`
}

// NotComputed is a candidate that was not computed, with the reason.
func NotComputed(reason string) Candidate {
	return Candidate{Datasets: []DatasetUse{}, Incomplete: []Incomplete{}, Objects: []TypeDelta{}, Links: []TypeDelta{}, Unchecked: []string{UncheckedValues}, Reason: reason}
}

// ObjectsRemoved and the others are the sums over the types of what is taken away and what is made new.
func (c Candidate) ObjectsRemoved() int64 {
	return sumOf(c.Objects, func(d TypeDelta) int64 { return d.Removed })
}
func (c Candidate) ObjectsAdded() int64 {
	return sumOf(c.Objects, func(d TypeDelta) int64 { return d.Added })
}
func (c Candidate) ObjectsModified() int64 {
	return sumOf(c.Objects, func(d TypeDelta) int64 { return d.Modified })
}
func (c Candidate) LinksRemoved() int64 {
	return sumOf(c.Links, func(d TypeDelta) int64 { return d.Removed })
}
func (c Candidate) LinksAdded() int64 {
	return sumOf(c.Links, func(d TypeDelta) int64 { return d.Added })
}

func sumOf(ds []TypeDelta, f func(TypeDelta) int64) int64 {
	var n int64
	for _, d := range ds {
		n += f(d)
	}
	return n
}

// CandidateInput is what a candidate is computed from: the plans of the head, the plans of the proposal's set, and the records.
type CandidateInput struct {
	Base, Next []*ingest.Plan
	Records    Records
	Limits     CandidateLimits
}

// ComputeCandidate computes the candidate KG and its difference from the KG of the head. It never fails the call: a candidate that cannot be computed is
// one with Computed false and the reason.
func ComputeCandidate(ctx context.Context, in CandidateInput) Candidate {
	lim := in.Limits.withDefaults()
	out := NotComputed("")
	if in.Records == nil {
		return NotComputed(ReasonNoRecords)
	}
	ctx, cancel := context.WithTimeout(ctx, lim.Timeout)
	defer cancel()
	c := &candidateRun{in: in, lim: lim, ctx: ctx, rows: map[string]*usedRows{}, out: &out}
	if reason := c.run(); reason != "" {
		out = NotComputed(reason)
	}
	return out
}

// usedRows are the records of a dataset as rows, and the weight of each (how many records of the dataset it stands for).
type usedRows struct {
	rows   []ingest.Row
	weight float64
	none   bool
}

type candidateRun struct {
	in   CandidateInput
	lim  CandidateLimits
	ctx  context.Context
	rows map[string]*usedRows
	out  *Candidate
}

func (c *candidateRun) run() string {
	base := bySource(c.in.Base)
	next := bySource(c.in.Next)
	sources := unionKeys(base, next)
	datasets := 0
	for _, s := range sources {
		for _, p := range base[s] {
			datasets += len(p.Source.Datasets)
		}
	}
	share := c.lim.RowsPerDataset
	if datasets > 0 && c.lim.RowsTotal/datasets < share {
		share = max(c.lim.RowsTotal/datasets, 1000)
	}
	baseObj, nextObj := newCounts(), newCounts()
	var found bool
	for _, s := range sources {
		bp, np := base[s], next[s]
		if len(bp) == 0 {
			c.out.Incomplete = append(c.out.Incomplete, Incomplete{Source: s, Reason: IncompleteNewSource})
			continue
		}
		bres, reason := c.previews(s, bp, share)
		if reason != "" {
			return reason
		}
		if bres == nil {
			c.out.Incomplete = append(c.out.Incomplete, Incomplete{Source: s, Reason: IncompleteNoRecords})
			continue
		}
		found = true
		bres.addTo(baseObj)
		nres := bres
		if !samePlans(bp, np) {
			var inc *Incomplete
			if nres, inc = c.nextPreviews(s, bp, np, share); inc != nil {
				c.out.Incomplete = append(c.out.Incomplete, *inc)
				nres = bres
			}
		}
		nres.addTo(nextObj)
	}
	if !found {
		return ReasonNoSource
	}
	c.out.Computed = true
	c.out.Unchecked = []string{UncheckedRanking}
	c.diff(baseObj, nextObj)
	return ""
}

// bySource groups the plans by the id of their source, in the order they come.
func bySource(plans []*ingest.Plan) map[string][]*ingest.Plan {
	out := map[string][]*ingest.Plan{}
	for _, p := range plans {
		out[p.Source.ID] = append(out[p.Source.ID], p)
	}
	return out
}

func unionKeys(a, b map[string][]*ingest.Plan) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range []map[string][]*ingest.Plan{a, b} {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

// samePlans says that the plans of a source are the same before and after: the same source and the same mappings.
func samePlans(a, b []*ingest.Plan) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !reflect.DeepEqual(a[i].Source, b[i].Source) || !reflect.DeepEqual(a[i].Mapping, b[i].Mapping) {
			return false
		}
	}
	return true
}

// previewed is what the plans of a source make of its records.
type previewed struct {
	previews []ingest.SamplePreview
	weights  map[string]float64
}

// previews reads the records of the datasets of the plans of the head and previews each plan; nil says the KG keeps none of the source.
func (c *candidateRun) previews(source string, plans []*ingest.Plan, share int) (*previewed, string) {
	out := &previewed{weights: map[string]float64{}}
	got := false
	for _, p := range plans {
		rows := map[string][]ingest.Row{}
		for _, ds := range p.Source.Datasets {
			ur, reason := c.read(source, ds, share)
			if reason != "" {
				return nil, reason
			}
			if ur.none {
				continue
			}
			got = true
			rows[ds.ID] = ur.rows
			out.weights[ds.ID] = ur.weight
		}
		pv, err := ingest.PreviewRows(p, rows)
		if err != nil {
			return nil, ReasonReadFailed
		}
		out.previews = append(out.previews, pv)
	}
	if !got {
		return nil, ""
	}
	return out, ""
}

// nextPreviews previews the plans of the candidate, from the records of the head's declaration. It says why it could not when a dataset is declared another way.
func (c *candidateRun) nextPreviews(source string, base, next []*ingest.Plan, share int) (*previewed, *Incomplete) {
	declared := map[string]ingest.Dataset{}
	for _, p := range base {
		for _, ds := range p.Source.Datasets {
			declared[ds.ID] = ds
		}
	}
	if changed := changedDeclarations(declared, next); len(changed) > 0 {
		return nil, &Incomplete{Source: source, Reason: IncompleteDeclaration, Datasets: changed}
	}
	out := &previewed{weights: map[string]float64{}}
	for _, p := range next {
		rows := map[string][]ingest.Row{}
		for _, ds := range p.Source.Datasets {
			ur, _ := c.read(source, declared[ds.ID], share)
			if ur == nil || ur.none {
				continue
			}
			rows[ds.ID] = ur.rows
			out.weights[ds.ID] = ur.weight
		}
		pv, err := ingest.PreviewRows(p, rows)
		if err != nil {
			return nil, &Incomplete{Source: source, Reason: ReasonReadFailed}
		}
		out.previews = append(out.previews, pv)
	}
	return out, nil
}

// changedDeclarations names, in order, the datasets of the plans that are declared another way than the head declares them, or are new.
func changedDeclarations(declared map[string]ingest.Dataset, next []*ingest.Plan) []string {
	var changed []string
	for _, p := range next {
		for _, ds := range p.Source.Datasets {
			if was, ok := declared[ds.ID]; !ok || !ingest.SameDeclaration(was, ds) {
				changed = append(changed, ds.ID)
			}
		}
	}
	sort.Strings(changed)
	return changed
}

// read gives the records of a dataset, once for the whole computation.
func (c *candidateRun) read(source string, ds ingest.Dataset, share int) (*usedRows, string) {
	key := source + "\x00" + ds.ID
	if ur, ok := c.rows[key]; ok {
		return ur, ""
	}
	if c.ctx.Err() != nil {
		return nil, ReasonTimeLimit
	}
	recs, err := c.in.Records.StoredRecords(c.ctx, source, ds.ID, share)
	if err != nil {
		if c.ctx.Err() != nil {
			return nil, ReasonTimeLimit
		}
		return nil, ReasonReadFailed
	}
	ur := &usedRows{weight: 1}
	if recs.Total == 0 || len(recs.Keys) == 0 {
		ur.none = true
		c.rows[key] = ur
		return ur, ""
	}
	if ur.rows, err = ingest.RowsOf(recs, ingest.ColumnNames(ds)); err != nil {
		return nil, ReasonReadFailed
	}
	if recs.Sampled {
		ur.weight = float64(recs.Total) / float64(len(recs.Keys))
		c.out.Sampled = true
	}
	c.rows[key] = ur
	c.out.Datasets = append(c.out.Datasets, DatasetUse{Source: source, Dataset: ds.ID, Stored: recs.Total, Used: len(recs.Keys), Sampled: recs.Sampled})
	return ur, ""
}

// counts are the objects (by object type, the weight of each first key) and the links (by link type) of one side.
type counts struct {
	objects map[string]map[ingest.KeyHash]float64
	// values are the hashes of the values of each object of a type, by the hash of its first key.
	values map[string]map[ingest.KeyHash]uint64
	links  map[string]float64
}

func newCounts() *counts {
	return &counts{objects: map[string]map[ingest.KeyHash]float64{}, values: map[string]map[ingest.KeyHash]uint64{}, links: map[string]float64{}}
}

// addTo puts what the previews make into the counts.
func (p *previewed) addTo(c *counts) {
	for _, pv := range p.previews {
		for _, ds := range pv.Datasets {
			w := p.weights[ds.Dataset]
			if w == 0 {
				w = 1
			}
			for _, f := range ds.Feeds {
				set := c.objects[f.ObjectType]
				if set == nil {
					set = map[ingest.KeyHash]float64{}
					c.objects[f.ObjectType] = set
				}
				for h := range f.Sigs {
					set[h] = w
				}
				vals := c.values[f.ObjectType]
				if vals == nil {
					vals = map[ingest.KeyHash]uint64{}
					c.values[f.ObjectType] = vals
				}
				for h, v := range f.Values {
					vals[h] ^= v
				}
			}
		}
		for _, l := range pv.Links {
			c.links[l.LinkType] += float64(l.Matched) * p.linkWeight()
		}
	}
}

func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// linkWeight is how many records a link end stands for: the weight of the most sampled dataset of the source (a link joins rows of datasets that may be
// sampled by different shares, so the estimate is the cautious one).
func (p *previewed) linkWeight() float64 {
	w := 1.0
	for _, v := range p.weights {
		w = max(w, v)
	}
	return w
}
