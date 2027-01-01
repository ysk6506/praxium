package ingest

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// IdentifyFeedsOf says what the identification needs of the feeds of the plans of the sources of a KG, by the number of the source.
func IdentifyFeedsOf(plans map[int64]*Plan) []IdentifyFeed {
	var srcs []int64
	for src := range plans {
		srcs = append(srcs, src)
	}
	sort.Slice(srcs, func(i, j int) bool { return srcs[i] < srcs[j] })
	var out []IdentifyFeed
	for _, src := range srcs {
		out = append(out, plans[src].IdentifyFeeds(src)...)
	}
	return out
}

// FeedIDs are the ids of the feeds of the sources of the bundle, by the number of the source and the number of the feed.
func (b *PlanBundle) FeedIDs() map[[2]int64]string {
	out := map[[2]int64]string{}
	for _, f := range IdentifyFeedsOf(b.plans) {
		out[[2]int64{f.SrcNo, int64(f.Feed)}] = f.ID
	}
	return out
}

// IdentifyFeeds says what the identification needs of every feed of the plan of the source numbered srcNo, by the number the rows
// received give the feed (the place of the feed in the mapping).
func (p *Plan) IdentifyFeeds(srcNo int64) []IdentifyFeed {
	out := make([]IdentifyFeed, 0, len(p.feeds))
	for _, fp := range p.feeds {
		f := IdentifyFeed{SrcNo: srcNo, Feed: fp.index, ID: fp.feed.ID, TypeNo: fp.typ.TypeNo, Creates: fp.feed.CreatesObjects, Retires: fp.feed.CreatesObjects && fp.feed.RetiresObjects, NameCol: p.nameCell(fp)}
		for ord := range fp.keys {
			k := IdentifyKey{Ord: ord, ModelOrd: fp.keys[ord].modelOrd, Strong: fp.keys[ord].strong}
			for _, c := range fp.keys[ord].ctxs() {
				k.Contexts = append(k.Contexts, c.link.Name+" "+c.parent.Name+" by "+c.key.name)
				if !slices.Contains(f.ContextLinks, c.link.LinkTypeNo) {
					f.ContextLinks = append(f.ContextLinks, c.link.LinkTypeNo)
				}
				if !slices.Contains(f.ContextParents, c.parent.TypeNo) {
					f.ContextParents = append(f.ContextParents, c.parent.TypeNo)
				}
			}
			f.Keys = append(f.Keys, k)
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Feed < out[j].Feed })
	return out
}

// nameCell is the place, among the cells of a record of the dataset of the feed, of the cell the attribute name is read from: -1 when
// the feed gives no name or reads a dataset that a refinement makes (its columns are not the cells of the record).
func (p *Plan) nameCell(fp *feedPlan) int {
	if fp.nameCol == "" {
		return -1
	}
	for _, ds := range p.Source.Datasets {
		if ds.ID != fp.feed.Dataset {
			continue
		}
		for i, c := range ds.Columns {
			if c.Name == fp.nameCol {
				return i
			}
		}
	}
	return -1
}

// PlanKeys is the KeyMaker that reads the cells of a record by the plan of its source: the same preparation the receiving does, so
// a key made again is the key the receiving would have made of the same cells.
type PlanKeys struct {
	plans map[int64]*Plan
	preps map[prepKey]*Preparer
}

type prepKey struct {
	src     int64
	dataset string
}

var _ KeyMaker = (*PlanKeys)(nil)

// NewPlanKeys makes the key maker of the plans of the sources of a KG, by the number of the source.
func NewPlanKeys(plans map[int64]*Plan) *PlanKeys {
	return &PlanKeys{plans: plans, preps: map[prepKey]*Preparer{}}
}

func (k *PlanKeys) preparer(src int64, dataset string) (*Preparer, error) {
	key := prepKey{src, dataset}
	if pr, ok := k.preps[key]; ok {
		return pr, nil
	}
	plan, ok := k.plans[src]
	if !ok {
		return nil, kernel.Errorf(kernel.CodeNotFound, "the plan of the source %d is not given, so its records cannot be read again", src)
	}
	pr, err := NewPreparer(plan, dataset)
	if err != nil {
		return nil, err
	}
	k.preps[key] = pr
	return pr, nil
}

// rowOf is the row a record's cells make, by the columns the dataset declares.
func (pr *Preparer) rowOf(key string, cells []string) (Row, error) {
	if len(cells) != len(pr.dataset.Columns) {
		return Row{}, kernel.Errorf(kernel.CodeInternal, "the record %q keeps %d cells and dataset %s declares %d columns", key, len(cells), pr.dataset.ID, len(pr.dataset.Columns))
	}
	row := Row{Key: key, Fields: make(map[string]string, len(cells))}
	for i, c := range pr.dataset.Columns {
		row.Fields[c.Name] = cells[i]
	}
	return row, nil
}

// Misfit says whether the cells kept for a record are not the cells the dataset declares now (another number of them: the record was kept
// under an earlier declaration of the dataset), and gives the problem each feed that reads the dataset has of the record. A record whose
// cells are not the columns is not read by the declaration of now (ADR-0237): it makes no key and is received again when its dataset is read. A
// source with no plan and a dataset the plan does not have are not misfits: Rebuild says what is wrong with them.
func (k *PlanKeys) Misfit(src int64, dataset string, cells int) ([]RebuiltProblem, bool) {
	pr, err := k.preparer(src, dataset)
	if err != nil || cells == len(pr.dataset.Columns) {
		return nil, false
	}
	reason := "the cells kept for the record are those of another declaration of the dataset (" + strconv.Itoa(cells) + " cells, " +
		strconv.Itoa(len(pr.dataset.Columns)) + " columns declared); the record is read again when the dataset is read"
	out := make([]RebuiltProblem, 0, len(pr.feeds))
	for _, pf := range pr.feeds {
		out = append(out, RebuiltProblem{Feed: pf.fp.index, Kind: ProblemShapeChanged, Reason: reason})
	}
	return out, true
}

// Rebuild makes the keys, the ends and the claims of the records from their cells.
func (k *PlanKeys) Rebuild(src int64, dataset string, rows []RebuildRow) ([]RebuiltRow, error) {
	pr, err := k.preparer(src, dataset)
	if err != nil {
		return nil, err
	}
	page := Page{Dataset: dataset, Rows: make([]Row, len(rows))}
	for i, r := range rows {
		if page.Rows[i], err = pr.rowOf(r.Key, r.Fields); err != nil {
			return nil, err
		}
	}
	sp, err := pr.Prepare(page)
	if err != nil {
		return nil, err
	}
	out := make([]RebuiltRow, len(rows))
	for i, r := range rows {
		out[i].Rid = r.Rid
	}
	for _, key := range sp.Keys {
		out[key.No].Keys = append(out[key.No].Keys, key)
	}
	for _, p := range sp.Parents {
		out[p.No].Parents = append(out[p.No].Parents, p)
	}
	for _, e := range sp.Ends {
		out[e.No].Ends = append(out[e.No].Ends, e)
	}
	for _, c := range slices.Concat(sp.Claims, sp.KeyValues) {
		out[c.No].Claims = append(out[c.No].Claims, c)
	}
	pr.rebuiltProblems(sp.Problems, out)
	return out, nil
}

// rebuiltProblems gives the records the problems the preparation found of them, each with the number of its feed. A page of records has no
// problem of the page (no header, no line that was not read): every problem is of a record and a feed.
func (pr *Preparer) rebuiltProblems(problems []StageProblem, out []RebuiltRow) {
	feedNo := make(map[string]int, len(pr.feeds))
	for _, pf := range pr.feeds {
		feedNo[pf.fp.feed.ID] = pf.fp.index
	}
	for _, p := range problems {
		if p.No >= 0 {
			out[p.No].Problems = append(out[p.No].Problems, RebuiltProblem{Feed: feedNo[p.Feed], Kind: p.Kind, Field: p.Field, Reason: p.Reason})
		}
	}
}

// Answer makes the id of a new object that has a parent: the key of its feed, the parent's id in the place of the context, and the
// type. It says too whether the object has a name, by the rule the current flow has for it: the value of the attribute name when the
// row gives one, else the first value of the key that is not the context.
func (k *PlanKeys) Answer(a AskRow) (Answer, error) {
	out := Answer{Round: a.Round, Label: a.Label}
	pr, err := k.preparer(a.SrcNo, a.Dataset)
	if err != nil {
		return out, err
	}
	row, err := pr.rowOf(a.Key, a.Fields)
	if err != nil {
		return out, err
	}
	views, _ := pr.refine(row)
	pf, ok := pr.feedByIndex(a.Feed)
	if !ok || a.Ord < 0 || a.Ord >= len(pf.keys) {
		return out, kernel.Errorf(kernel.CodeInternal, "the feed %d has no key %d", a.Feed, a.Ord)
	}
	pk := &pf.keys[a.Ord]
	f, _, formed := pr.formOne(pk, views[pr.ids[pf.fp.feed.Dataset]].row)
	if !formed {
		out.Missing = true
		return out, nil
	}
	parts := keyParts(pk.kp, f.own)
	if pk.kp.ctx != nil {
		if err := putParents(parts, a.ParentRef, len(pk.kp.ctxs())); err != nil {
			return out, err
		}
	}
	// the key of a row with no name still has an id: it finds the object there is, and only a new object needs the name
	out.Missing = objectName(pf.fp, views[pr.ids[pf.fp.feed.Dataset]].row, f.own) == ""
	id, err := graph.NewObjectID(pf.fp.typ.ID, parts)
	if err != nil {
		return out, err
	}
	out.Ref = id.String()
	return out, nil
}

func (pr *Preparer) feedByIndex(index int) (preparedFeed, bool) {
	for _, pf := range pr.feeds {
		if pf.fp.index == index {
			return pf, true
		}
	}
	return preparedFeed{}, false
}

// objectName is the name an object of a row gets (the rule of derivation, merge.go): the attribute name when the row gives a value
// for it, else the first value of the key that is not the context. It is empty when the row gives neither, and then no object is made.
func objectName(fp *feedPlan, row Row, own []graph.KeyPart) string {
	for i := range fp.attrs {
		a := &fp.attrs[i]
		if a.prop.Name != "name" {
			continue
		}
		if v, has, reason := cellValue(a.valueSpec, row.Fields[a.column]); has && reason == "" {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	if len(own) > 0 {
		return own[0].Value
	}
	return ""
}

// putParents gives the context parts of a key (the first n parts) the parents they hang from: the ids the identification found, joined by commas,
// the id of the first context first (ADR-0262).
func putParents(parts []graph.KeyPart, text string, n int) error {
	ids := strings.Split(text, ",")
	if len(ids) != n {
		return kernel.Errorf(kernel.CodeInternal, "a key has %d contexts and the identification gave %d parents", n, len(ids))
	}
	for i, t := range ids {
		parent, err := kernel.ParseID[graph.ObjectKind](t)
		if err != nil {
			return err
		}
		parts[i].Objects = []graph.ObjectID{parent}
	}
	return nil
}
