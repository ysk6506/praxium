package ingest

import (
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
	for id, recs := range samples {
		if !p.hasDataset(id) {
			return out, kernel.Errorf(kernel.CodeNotFound, "the source has no dataset %s", id)
		}
		if len(recs) > maxRows {
			return out, kernel.Errorf(kernel.CodeInvalidValue, "dataset %s has %d rows in the sample; a preview takes at most %d", id, len(recs), maxRows)
		}
	}
	ids := make([]string, 0, len(samples))
	for id := range samples {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	fromEnds := map[int][]string{}
	toEnds := map[int]map[string]bool{}
	given := map[string]bool{}
	for _, id := range ids {
		given[id] = true
		ds, ends, err := previewDataset(p, id, samples[id], &out)
		if err != nil {
			return out, err
		}
		out.Datasets = append(out.Datasets, ds)
		for _, e := range ends {
			switch e.Side {
			case "from":
				fromEnds[e.Def] = append(fromEnds[e.Def], e.Lookup)
			default:
				if toEnds[e.Def] == nil {
					toEnds[e.Def] = map[string]bool{}
				}
				toEnds[e.Def][e.Lookup] = true
			}
		}
	}
	for i, lp := range p.links {
		l := SampleLink{Link: lp.def.ID, LinkType: lp.def.LinkType, FromEnds: len(fromEnds[i]), ToEnds: len(toEnds[i]), ToDatasetGiven: given[p.roots[lp.to.feed.Dataset]]}
		for _, lookup := range fromEnds[i] {
			if toEnds[i][lookup] {
				l.Matched++
			} else {
				l.OutsideMay++
			}
		}
		if l.FromEnds > 0 || l.ToEnds > 0 {
			out.Links = append(out.Links, l)
		}
	}
	out.Unchecked = []string{UncheckedKeyOverlap, UncheckedCardinal, UncheckedMerge}
	return out, nil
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
	page := Page{Dataset: id}
	seen := map[string]bool{}
	for i, rec := range recs {
		t := builder.Record(rec, i+1, "")
		page.Rows = append(page.Rows, t.Rows...)
		page.Unreadable = append(page.Unreadable, t.Unreadable...)
		for _, n := range t.Skipped {
			ds.Skipped += n
		}
	}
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
	sp, err := pr.Prepare(page)
	if err != nil {
		return ds, nil, err
	}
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
	return ds, sp.Ends, nil
}

// previewFeeds counts, for each feed of the dataset, the rows that gave a key, the distinct first keys, the rows that gave none and the claims.
func previewFeeds(p *Plan, dataset string, sp StagePage) []SampleFeed {
	var out []SampleFeed
	for _, fp := range p.feeds {
		if p.roots[fp.feed.Dataset] != dataset {
			continue
		}
		f := SampleFeed{Feed: fp.feed.ID, ObjectType: fp.feed.ObjectType}
		first := map[int]StageKey{}
		for _, k := range sp.Keys {
			if k.Feed != fp.index || k.Held {
				continue
			}
			if have, ok := first[k.No]; !ok || k.ModelOrd < have.ModelOrd || (k.ModelOrd == have.ModelOrd && k.Ord < have.Ord) {
				first[k.No] = k
			}
		}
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
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return strings.Compare(out[i].Feed, out[j].Feed) < 0 })
	return out
}
