package query

import (
	"context"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The difference of two KG versions (ADR-0009 decision 3, kg-storage.md 6, REQ-130): what an object, an attribute or a link was
// and is, read from the two sealed versions side by side. Both are read in id order and walked together, so the answer needs no
// more memory than a page of each and is the same however the versions came about. A volatile attribute has no history and is
// not in a version, so it is not in the difference.

// Kinds of change in a difference (the words of the change list, kg-queries.md 3).
const (
	DiffAdded   = "added"
	DiffChanged = "changed"
	DiffRetired = "retired"
)

// Entities of a difference.
const (
	DiffObject = "object"
	DiffLink   = "link"
)

// DiffInput is the input of the difference: the KG, the version it is read from and the one it is read to (both ids of sealed
// versions of the KG), and what narrows it. Common.Limit and Common.Cursor page the items; Common.Shape summary gives the counts
// only. kg_version_id and change_seq of Common are not used here: the two versions are the read points.
type DiffInput struct {
	Common
	From, To string
	// Entity is object or link; empty is both.
	Entity string
	// Type is an object type name or a link type name; empty is every type.
	Type string
	// Changes is any of added, changed and retired; empty is all three.
	Changes []string
}

// DiffVersion names one side of a difference.
type DiffVersion struct {
	KGVersionID string `json:"kg_version_id"`
	ChangeSeq   int64  `json:"change_seq"`
}

// DiffCount counts the changes of one entity kind.
type DiffCount struct {
	Added   int `json:"added"`
	Changed int `json:"changed"`
	Retired int `json:"retired"`
}

// DiffCounts counts what the caller may see, apart from the page: hidden objects and the links at them are not counted.
type DiffCounts struct {
	Objects DiffCount `json:"objects"`
	Links   DiffCount `json:"links"`
}

// DiffField is one field of an object or a link that is not an attribute: display_name, grade and basis.
type DiffField struct {
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// DiffAttribute is one attribute of a changed entity: added (it has a value now), removed (it has none now) or changed. A value
// the caller may not read is masked: the attribute and its change are there, the values are not (access-control.md 7-3).
type DiffAttribute struct {
	Name         string `json:"name"`
	Change       string `json:"change"`
	Before       any    `json:"before"`
	After        any    `json:"after"`
	Masked       bool   `json:"masked,omitempty"`
	BeforeGrade  string `json:"before_grade,omitempty"`
	AfterGrade   string `json:"after_grade,omitempty"`
	BeforeBasis  string `json:"before_basis,omitempty"`
	AfterBasis   string `json:"after_basis,omitempty"`
	GradeChanged bool   `json:"grade_changed,omitempty"`
}

// DiffItem is one object or link that differs. A changed one lists what changed in it; an added or retired one is named only.
type DiffItem struct {
	Entity      string          `json:"entity"`
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	Change      string          `json:"change"`
	DisplayName string          `json:"display_name,omitempty"`
	SrcID       string          `json:"src_id,omitempty"`
	DstID       string          `json:"dst_id,omitempty"`
	Fields      []DiffField     `json:"fields,omitempty"`
	Attributes  []DiffAttribute `json:"attributes,omitempty"`
}

// DiffData is the body of the answer of the difference.
type DiffData struct {
	From   DiffVersion `json:"from"`
	To     DiffVersion `json:"to"`
	Counts DiffCounts  `json:"counts"`
	Items  []DiffItem  `json:"items,omitempty"`
}

// CodeVersionNotFound is a KG version that does not exist in the KG (not_found.resource).
const CodeVersionNotFound kernel.Code = "query_version_not_found"

// versionMissing says which version was not found.
type versionMissing struct {
	id  string
	err *kernel.Error
}

func (e *versionMissing) Error() string { return e.err.Error() }
func (e *versionMissing) Unwrap() error { return e.err }

// MissingVersionOf is the id of the version an error says is not there, or "".
func MissingVersionOf(err error) string {
	for err != nil {
		if m, ok := err.(*versionMissing); ok {
			return m.id
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return ""
		}
		err = u.Unwrap()
	}
	return ""
}

// Diff answers the difference of two versions of a KG, from the first to the second, as far as the caller may read.
func (e *Engine) Diff(ctx context.Context, in DiffInput, f ReadFilter) (Answer[DiffData], error) {
	var zero Answer[DiffData]
	c, err := e.normalize(in.Common)
	if err != nil {
		return zero, err
	}
	in.Common = c
	if err := e.checkDiffInput(in); err != nil {
		return zero, err
	}
	kg, from, to, err := e.diffVersions(ctx, in)
	if err != nil {
		return zero, err
	}
	d := &differ{e: e, in: in, fp: fingerprint("diff", in.From, in.To, in.Entity, in.Type, in.Changes, in.Shape), want: wantSet(in.Changes)}
	if d.after, err = diffAfter(in, d.fp, kg); err != nil {
		return zero, err
	}
	if d.rFrom, err = e.openVersion(ctx, kg, c, from, f); err != nil {
		return zero, err
	}
	if d.rTo, err = e.openVersion(ctx, kg, c, to, f); err != nil {
		return zero, err
	}
	if err := d.run(ctx); err != nil {
		return zero, err
	}
	data := DiffData{From: DiffVersion{from.ID.String(), from.SealedSeq}, To: DiffVersion{to.ID.String(), to.SealedSeq}, Counts: d.counts, Items: d.items}
	if in.Shape == ShapeItems && data.Items == nil {
		data.Items = []DiffItem{}
	}
	rc := ResultComplete{Total: d.total, Returned: len(d.items)}
	if d.more {
		reason := "limit"
		rc.Truncated, rc.Reason = true, &reason
		next := cursor{Gen: kg.Generation, Seq: to.SealedSeq, Version: to.ID.String(), Query: d.fp, After: d.items[len(d.items)-1].key()}.encode()
		rc.NextCursor = &next
	}
	env, err := e.envelope(ctx, d.rTo, rc)
	if err != nil {
		return zero, err
	}
	return Answer[DiffData]{Meta: env, Data: data}, nil
}

// diffVersions finds the KG and the two versions of the input in it.
func (e *Engine) diffVersions(ctx context.Context, in DiffInput) (kg graph.KG, from, to graph.Version, err error) {
	if kg, err = e.src.GetKG(ctx, in.KG); err != nil {
		return
	}
	vs, err := e.src.Versions(ctx, kg.ID)
	if err != nil {
		return
	}
	if from, err = findVersion(vs, in.From); err != nil {
		return
	}
	to, err = findVersion(vs, in.To)
	return
}

// diffAfter is the place after which the page of a cursor starts, or "" for the first page.
func diffAfter(in DiffInput, fp string, kg graph.KG) (string, error) {
	if in.Cursor == "" {
		return "", nil
	}
	cur, err := decodeCursor(in.Cursor, fp)
	if err != nil {
		return "", err
	}
	if cur.Gen != kg.Generation {
		return "", kernel.Errorf(graph.CodeGenerationChanged, "the cursor is of generation %d, the KG is at %d", cur.Gen, kg.Generation)
	}
	return cur.After, nil
}

func (e *Engine) checkDiffInput(in DiffInput) error {
	switch {
	case in.From == "":
		return inputf("from", "give the version to read the difference from")
	case in.To == "":
		return inputf("to", "give the version to read the difference to")
	case in.KGVersionID != "" || in.ChangeSeq != nil:
		return inputf("kg_version_id", "a difference is read between the two versions of its path, not at kg_version_id or change_seq")
	}
	return e.checkDiffFilters(in)
}

func (e *Engine) checkDiffFilters(in DiffInput) error {
	if in.Entity != "" && in.Entity != DiffObject && in.Entity != DiffLink {
		return inputf("entity", "entity %q is not object or link", in.Entity)
	}
	if in.Type != "" && !e.knowsType(in.Type) {
		return inputf("type", "no object type or link type %q", in.Type)
	}
	for _, ch := range in.Changes {
		if ch != DiffAdded && ch != DiffChanged && ch != DiffRetired {
			return inputf("change", "change %q is not added, changed or retired", ch)
		}
	}
	return nil
}

// knowsType says whether the name is an object type or a link type.
func (e *Engine) knowsType(name string) bool {
	if _, ok := e.types.byName[name]; ok {
		return true
	}
	for _, lt := range e.links {
		if lt.Name == name {
			return true
		}
	}
	return false
}

func wantSet(changes []string) map[string]bool {
	out := map[string]bool{DiffAdded: true, DiffChanged: true, DiffRetired: true}
	if len(changes) == 0 {
		return out
	}
	out = map[string]bool{}
	for _, ch := range changes {
		out[ch] = true
	}
	return out
}

func findVersion(vs []graph.Version, id string) (graph.Version, error) {
	for _, v := range vs {
		if v.ID.String() == id {
			return v, nil
		}
	}
	return graph.Version{}, &versionMissing{id: id, err: kernel.Errorf(CodeVersionNotFound, "no version %q in the KG", id)}
}

// openVersion opens the snapshot of one sealed version.
func (e *Engine) openVersion(ctx context.Context, kg graph.KG, c Common, v graph.Version, f ReadFilter) (*read, error) {
	snap, err := e.src.Snapshot(ctx, graph.ReadPoint{KG: kg.ID, Generation: kg.Generation, Kind: graph.ReadVersion, Version: v.ID})
	if err != nil {
		return nil, err
	}
	return &read{kg: kg, c: c, filter: f, use: newUsage(e.clock.Now()), hid: newHidden(), cache: map[graph.ObjectID]visible{}, snap: snap, info: snap.Info()}, nil
}

// key is the place of an item in the order of the answer: the objects by id, then the links by id.
func (it DiffItem) key() string { return diffKey(it.Entity, it.ID) }

func diffKey(entity, id string) string {
	if entity == DiffObject {
		return "1:" + id
	}
	return "2:" + id
}

// Versions lists the sealed versions of a KG, oldest first (the versions query, kg-queries.md 3).
func (e *Engine) Versions(ctx context.Context, ref string) (graph.KG, []graph.Version, error) {
	kg, err := e.src.GetKG(ctx, ref)
	if err != nil {
		return kg, nil, err
	}
	vs, err := e.src.Versions(ctx, kg.ID)
	if err != nil {
		return kg, nil, err
	}
	sort.Slice(vs, func(i, j int) bool { return vs[i].No < vs[j].No })
	return kg, vs, nil
}
