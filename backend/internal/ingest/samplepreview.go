package ingest

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The preview of a mapping by the rows of a sample (REQ-446, source-editing.md 8). It only computes: it reads the rows it is
// given, opens no secret and makes no request, and it uses the same row-by-row work as the receiving step of a run (Preparer).
// What a sample cannot tell is said so (Unchecked): a sample may be a part of a dataset, so a key that does not repeat in it may
// repeat outside it, a link end whose other end is not in it may have it outside, and the merge with what the KG holds is not shown.

// What a preview does not tell, as short stable names.
const (
	UncheckedKeyOverlap = "natural_key_overlap_outside_sample"
	UncheckedCardinal   = "link_cardinality"
	UncheckedMerge      = "merge_with_kg"
)

// SamplePreview is what the rows of a sample make of a plan.
type SamplePreview struct {
	Datasets  []SampleDataset
	Links     []SampleLink
	Problems  []SampleProblem
	Unchecked []string
}

// SampleDataset is what the rows given for one dataset make of it, with what each feed of the dataset makes of them.
type SampleDataset struct {
	Dataset string
	// Rows are the records given; Records are those that became rows, Unreadable those that gave no natural key (or are no
	// object), Skipped those passed over on purpose, Filtered the rows a refinement dropped.
	Rows, Records, Unreadable, Skipped, Filtered int
	// DuplicateKeys are the rows whose natural key an earlier row of the sample has (seen in the sample, so certain).
	DuplicateKeys int
	Feeds         []SampleFeed
}

// SampleFeed is what one feed makes of the rows of its dataset: how many rows gave an identity key (Keyed), how many distinct first
// keys they make (Distinct, so how many objects the sample shows at most), how many gave none (NoIdentity) and how many identifiers
// they claim.
type SampleFeed struct {
	Feed, ObjectType                    string
	Keyed, Distinct, NoIdentity, Claims int
	// Sigs are the first keys the rows gave, by their hashes, when the rows are those a KG keeps (PreviewRows): two previews of one set of rows tell
	// which objects the one makes and the other does not. A preview of a sample leaves it nil.
	Sigs map[KeyHash]struct{}
	// Values are, for the rows PreviewRows reads, a hash of the values the attributes of the feed give from the row, by the hash of the first key of the row: two
	// previews of one set of rows tell which objects the one gives other values than the other (ADR-0208). The attributes that are volatile are left out, for they
	// change with every run. A preview of a sample leaves it nil.
	Values map[KeyHash]uint64
}

// SampleLink is what one link definition makes of the sample: the ends of its from side, how many have the end of its to side in
// the sample and how many may have it outside it (the to side's dataset was not given, or it has no such end among the rows given).
type SampleLink struct {
	Link, LinkType      string
	FromEnds, ToEnds    int
	Matched, OutsideMay int
	// ToDatasetGiven says that rows were given for the dataset of the to side.
	ToDatasetGiven bool
}

// SampleProblem is something about a row that a run would set aside. The key and the reason may hold values of the source.
type SampleProblem struct {
	Dataset, Feed, Kind, Field, Key, Reason string
	// Row is the place of the record among those given (from 1), 0 for a problem that is about no row.
	Row int
}

// PreviewSamples computes what the rows given make of the plan. samples are the records by dataset id (JSON values as an API
// gives them, a number as a json.Number); a dataset the source does not have is an error, and so is one that has more rows than
// maxRows.
func PreviewSamples(p *Plan, samples map[string][]any, maxRows int) (SamplePreview, error) {
	var out SamplePreview
	if err := checkSamples(p, samples, maxRows); err != nil {
		return out, err
	}
	ids := make([]string, 0, len(samples))
	for id := range samples {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	ends := linkEnds{from: map[int][]string{}, to: map[int]map[string]bool{}}
	for _, id := range ids {
		ds, e, err := previewDataset(p, id, samples[id], &out)
		if err != nil {
			return out, err
		}
		out.Datasets = append(out.Datasets, ds)
		ends.add(e)
	}
	out.Links = ends.links(p, samples)
	out.Unchecked = []string{UncheckedKeyOverlap, UncheckedCardinal, UncheckedMerge}
	return out, nil
}

// checkSamples refuses a dataset the source does not have and one that has more rows than a preview takes.
func checkSamples(p *Plan, samples map[string][]any, maxRows int) error {
	for id, recs := range samples {
		if !p.hasDataset(id) {
			return kernel.Errorf(kernel.CodeNotFound, "the source has no dataset %s", id)
		}
		if len(recs) > maxRows {
			return kernel.Errorf(kernel.CodeInvalidValue, "dataset %s has %d rows in the sample; a preview takes at most %d", id, len(recs), maxRows)
		}
	}
	return nil
}

// linkEnds are the ends of the links the rows made, by the place of the link in the plan: the lookups of the from side (one for each
// row) and the lookups of the to side.
type linkEnds struct {
	from map[int][]string
	to   map[int]map[string]bool
}

func (le *linkEnds) add(ends []StageEnd) {
	for _, e := range ends {
		if e.Side == "from" {
			le.from[e.Def] = append(le.from[e.Def], e.Lookup)
			continue
		}
		if le.to[e.Def] == nil {
			le.to[e.Def] = map[string]bool{}
		}
		le.to[e.Def][e.Lookup] = true
	}
}

// links says, for each link that has an end among the rows, how many of its from ends have a to end among them.
func (le *linkEnds) links(p *Plan, samples map[string][]any) []SampleLink {
	var out []SampleLink
	for i, lp := range p.links {
		_, given := samples[p.roots[lp.to.feed.Dataset]]
		l := SampleLink{Link: lp.def.ID, LinkType: lp.def.LinkType, FromEnds: len(le.from[i]), ToEnds: len(le.to[i]), ToDatasetGiven: given}
		for _, lookup := range le.from[i] {
			if le.to[i][lookup] {
				l.Matched++
			} else {
				l.OutsideMay++
			}
		}
		if l.FromEnds > 0 || l.ToEnds > 0 {
			out = append(out, l)
		}
	}
	return out
}

func (p *Plan) hasDataset(id string) bool {
	for _, d := range p.Source.Datasets {
		if d.ID == id {
			return true
		}
	}
	return false
}

// previewDataset prepares the rows given for one dataset and tells what its feeds make of them; the ends of the links are given back
// for the links to be put together over all the datasets.
func previewDataset(p *Plan, id string, recs []any, out *SamplePreview) (SampleDataset, []StageEnd, error) {
	ds := SampleDataset{Dataset: id, Rows: len(recs)}
	var dsDef Dataset
	for _, d := range p.Source.Datasets {
		if d.ID == id {
			dsDef = d
		}
	}
	builder, err := NewRowBuilder(dsDef)
	if err != nil {
		return ds, nil, err
	}
	pr, err := NewPreparer(p, id)
	if err != nil {
		return ds, nil, err
	}
	sp, err := pr.Prepare(sampleRows(builder, id, recs, &ds))
	if err != nil {
		return ds, nil, err
	}
	return finishDataset(p, id, sp, ds, out), sp.Ends, nil
}

// finishDataset counts what the prepared rows of a dataset make: the records that became rows, what each feed makes of them and the problems.
func finishDataset(p *Plan, id string, sp StagePage, ds SampleDataset, out *SamplePreview) SampleDataset {
	ds.Records, ds.Unreadable = len(sp.Records), sp.Unreadable
	for _, r := range sp.Records {
		if r.Filtered {
			ds.Filtered++
		}
	}
	ds.Feeds = previewFeeds(p, id, sp)
	for _, pb := range sp.Problems {
		out.Problems = append(out.Problems, SampleProblem{Dataset: id, Feed: pb.Feed, Kind: pb.Kind, Field: pb.Field, Key: pb.Key, Reason: pb.Reason, Row: pb.Line})
	}
	return ds
}

// PreviewRows is PreviewSamples for rows that are already rows: the records a KG keeps for a dataset (their cells are the declared columns), one row for
// each natural key. It makes what a run would make of them by the plan, and nothing else: it reads no source and writes nothing (REQ-219, ADR-0195). The
// merge with what the KG holds is not shown, as for a sample.
func PreviewRows(p *Plan, rows map[string][]Row) (SamplePreview, error) {
	var out SamplePreview
	ids := make([]string, 0, len(rows))
	for id := range rows {
		if !p.hasDataset(id) {
			return out, kernel.Errorf(kernel.CodeNotFound, "the source has no dataset %s", id)
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	ends := linkEnds{from: map[int][]string{}, to: map[int]map[string]bool{}}
	samples := map[string][]any{}
	for _, id := range ids {
		pr, err := NewPreparer(p, id)
		if err != nil {
			return out, err
		}
		sp, err := pr.Prepare(Page{Dataset: id, Rows: rows[id]})
		if err != nil {
			return out, err
		}
		ds := finishDataset(p, id, sp, SampleDataset{Dataset: id, Rows: len(rows[id])}, &out)
		for i := range ds.Feeds {
			ds.Feeds[i].Sigs = feedSigs(p, ds.Feeds[i].Feed, sp)
			ds.Feeds[i].Values = feedValues(pr, p, ds.Feeds[i].Feed, sp, rows[id])
		}
		out.Datasets = append(out.Datasets, ds)
		ends.add(sp.Ends)
		samples[id] = nil
	}
	out.Links = ends.links(p, samples)
	out.Unchecked = []string{UncheckedKeyOverlap, UncheckedCardinal, UncheckedMerge}
	return out, nil
}

// sampleRows makes the page a run would read from the records given: the rows they make, the ones it cannot read, and the first row of
// each natural key (a run keeps one row of a key); it counts the rows set aside in ds.
func sampleRows(builder *RowBuilder, id string, recs []any, ds *SampleDataset) Page {
	page := Page{Dataset: id}
	for i, rec := range recs {
		t := builder.Record(rec, i+1, "")
		page.Rows = append(page.Rows, t.Rows...)
		page.Unreadable = append(page.Unreadable, t.Unreadable...)
		for _, n := range t.Skipped {
			ds.Skipped += n
		}
	}
	seen := map[string]bool{}
	rows := page.Rows[:0:0]
	for _, r := range page.Rows {
		if seen[r.Key] {
			ds.DuplicateKeys++
			continue
		}
		seen[r.Key] = true
		rows = append(rows, r)
	}
	page.Rows = rows
	return page
}

// previewFeeds counts, for each feed of the dataset, the rows that gave a key, the distinct first keys, the rows that gave none and the claims.
func previewFeeds(p *Plan, dataset string, sp StagePage) []SampleFeed {
	var out []SampleFeed
	for _, fp := range p.feeds {
		if p.roots[fp.feed.Dataset] == dataset {
			out = append(out, previewFeed(fp, sp))
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.Compare(out[i].Feed, out[j].Feed) < 0 })
	return out
}

// previewFeed counts what one feed makes of the page.
func previewFeed(fp *feedPlan, sp StagePage) SampleFeed {
	f := SampleFeed{Feed: fp.feed.ID, ObjectType: fp.feed.ObjectType}
	first := firstKeys(fp.index, sp)
	sigs := map[string]bool{}
	for _, k := range first {
		sigs[k.Sig] = true
	}
	f.Keyed, f.Distinct = len(first), len(sigs)
	for _, c := range sp.Claims {
		if c.Feed == fp.index && !c.Held {
			f.Claims++
		}
	}
	for _, pb := range sp.Problems {
		if pb.Kind == ProblemMissingIdentity && pb.Feed == fp.feed.ID {
			f.NoIdentity++
		}
	}
	return f
}

// firstKeys gives, for each row that gave the feed a key, its first key (the one a run takes: the least in the order of the model).
func firstKeys(feed int, sp StagePage) map[int]StageKey {
	first := map[int]StageKey{}
	for _, k := range sp.Keys {
		if k.Feed != feed || k.Held {
			continue
		}
		have, ok := first[k.No]
		if !ok || k.ModelOrd < have.ModelOrd || (k.ModelOrd == have.ModelOrd && k.Ord < have.Ord) {
			first[k.No] = k
		}
	}
	return first
}

// feedSigs are the hashes of the first keys of the rows of one feed of the page.
func feedSigs(p *Plan, feed string, sp StagePage) map[KeyHash]struct{} {
	out := map[KeyHash]struct{}{}
	for _, fp := range p.feeds {
		if fp.feed.ID != feed {
			continue
		}
		for _, k := range firstKeys(fp.index, sp) {
			out[k.SigHash] = struct{}{}
		}
	}
	return out
}

// feedValues hashes, for each row of the page that gave the feed a first key, the values its attributes give (the cells after the refinements the feed reads, converted
// as a run converts them), by the hash of that key. A cell that is empty or wrong gives no value, as in a run. Rows that give the same first key are folded in one hash.
func feedValues(pr *Preparer, p *Plan, feed string, sp StagePage, rows []Row) map[KeyHash]uint64 {
	out := map[KeyHash]uint64{}
	for _, fp := range p.feeds {
		if fp.feed.ID != feed {
			continue
		}
		for no, k := range firstKeys(fp.index, sp) {
			if no < 0 || no >= len(rows) {
				continue
			}
			views, _ := pr.refine(rows[no])
			row := views[pr.ids[fp.feed.Dataset]].row
			out[k.SigHash] ^= valuesHash(fp, row)
		}
	}
	return out
}

// valuesHash is the hash of the values the attributes of a feed give from a row: the name of each attribute with its value, in the order of the names.
func valuesHash(fp *feedPlan, row Row) uint64 {
	parts := make([]string, 0, len(fp.attrs))
	for i := range fp.attrs {
		a := &fp.attrs[i]
		if a.volatile {
			continue
		}
		v, has, _ := cellValue(a.valueSpec, row.Fields[a.column])
		if !has {
			continue
		}
		parts = append(parts, a.prop.Name+"\x00"+fmt.Sprintf("%T:%v", v, v))
	}
	sort.Strings(parts)
	h := fnv.New64a()
	for _, part := range parts {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0xff})
	}
	return h.Sum64()
}
