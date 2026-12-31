package ingest

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The values of a few objects computed from the records that are stored, outside a run (ADR-0255 decision 3): a split gives back an object the merge took, and the two
// objects must hold the values their own records give the moment the split is applied, not the values they had before the merge and not the ones the merge left on the
// survivor. The rule is the one a run uses (ObjectComputer): the same election of the values of an attribute among the lines of an object, read from the same records.

// StoredLine is a record that stands under an object, as the computation reads it: Under is the id of the object it stands under.
type StoredLine struct {
	Under string
	Line  RecomputeLine
}

// StoredObject is what the computation needs of an object the KG has besides its records: the type, the name and the key it was first seen with.
type StoredObject struct {
	TypeNo   int
	Name     string
	FirstKey []byte
	// Retirable says a feed that retires objects made it: the object is retired once no record stands under it (ADR-0118).
	Retirable bool
}

// ObjectRecords are the records that stand under some objects and the objects themselves, by their ids.
type ObjectRecords struct {
	Lines   []StoredLine
	Objects map[string]StoredObject
}

// RecordsUnder is a record of runs that can read the stored records that stand under objects: the references of their identity that are solved, with the cells the raw
// records keep. It reads nothing but the KG and changes nothing.
type RecordsUnder interface {
	RecordsUnder(ctx context.Context, kg graph.KGID, objects []string) (ObjectRecords, error)
}

// Representative names a record that stands for an object of a decision of people (ADR-0266 decision 4): the numbers of its source and feed in the KG, and the hash of its
// source, dataset and original key.
type Representative struct {
	SrcNo int64
	Feed  int
	Hash  [16]byte
}

// Representing is a record of runs that can read the representative records of objects, at most most for each. It reads nothing but the KG and changes nothing.
type Representing interface {
	Representatives(ctx context.Context, kg graph.KGID, objects []string, most int) (map[string][]Representative, error)
}

// ValueGroup is an object whose values are computed and the records it is given: the ones Take says yes to, by the reference a value of the record carries as its source
// (the source, the dataset and the key of the record), among the records that stand under the objects asked for. A record is given to the first group that takes it.
type ValueGroup struct {
	Object string
	Take   func(ref string) bool
}

// GroupValues are the values of one object as the computation of the objects makes them. Made is false when the object has no record to make them of (the group took none) or
// they cannot be read: the caller keeps what it has.
type GroupValues struct {
	Object string
	// Lines is how many records the group was given, and Retirable whether the object is one a run retires when none stands under it.
	Lines      int
	Retirable  bool
	Made       bool
	Name       string
	Attrs      map[int]graph.Attr
	SourceRefs []string
	MinGrade   model.Grade
}

// ObjectMaker makes the ObjectComputer of a bundle for the KG kg: its keys hash the contents, and the values are seen at the time at.
func (b *PlanBundle) ObjectMaker(keys graph.KeyProvider, kg graph.KGID, at time.Time) *ObjectComputer {
	return NewObjectComputer(b.plans, b.hasher(keys, kg), b.recomputeStart(at, FlowSizes{}))
}

// refOf is the reference a value of a line carries as its source.
func (c *ObjectComputer) refOf(ln *RecomputeLine) (string, bool) {
	plan, ok := c.plans[ln.SrcNo]
	if !ok {
		return "", false
	}
	return plan.Source.ID + "/" + ln.Dataset + "/" + strings.ReplaceAll(ln.Key, keySep, "|"), true
}

// ComputeGroups makes the values of the groups from the records, by the rule of a run. The objects come back in the order of the groups.
func (c *ObjectComputer) ComputeGroups(rec ObjectRecords, groups []ValueGroup) ([]GroupValues, error) {
	taken := c.takenBy(rec, groups)
	page := RecomputePage{Last: true}
	for g := range groups {
		o, ok := rec.Objects[groups[g].Object]
		if !ok {
			continue
		}
		page.Objects = append(page.Objects, RecomputeObject{ObjNo: int64(g + 1), Ref: groups[g].Object, TypeNo: o.TypeNo, Name: o.Name, FirstKey: o.FirstKey, Lines: taken[g]})
	}
	made, err := c.Make(page)
	if err != nil {
		return nil, err
	}
	byNo := make(map[int64]RecomputedObject, len(made.Objects))
	for _, o := range made.Objects {
		byNo[o.ObjNo] = o
	}
	out := make([]GroupValues, len(groups))
	for g := range groups {
		out[g] = GroupValues{Object: groups[g].Object, Lines: len(taken[g]), Retirable: rec.Objects[groups[g].Object].Retirable}
		if o, ok := byNo[int64(g+1)]; ok {
			if err := out[g].fill(o); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// takenBy are the lines each group takes: the first group that takes the reference of a line has it.
func (c *ObjectComputer) takenBy(rec ObjectRecords, groups []ValueGroup) [][]RecomputeLine {
	taken := make([][]RecomputeLine, len(groups))
	for i := range rec.Lines {
		sl := &rec.Lines[i]
		ref, ok := c.refOf(&sl.Line)
		if !ok {
			continue
		}
		for g := range groups {
			if groups[g].Take(ref) {
				taken[g] = append(taken[g], sl.Line)
				break
			}
		}
	}
	return taken
}

// fill puts what the computation made of an object into its values.
func (v *GroupValues) fill(o RecomputedObject) error {
	attrs, err := graph.DecodeAttrs(o.Doc)
	if err != nil {
		return err
	}
	var refs []string
	if err := json.Unmarshal(o.SourceRefs, &refs); err != nil {
		return kernel.Wrap(kernel.CodeInternal, err, "the references of a computed object are not a list")
	}
	sort.Strings(refs)
	v.Made, v.Name, v.Attrs, v.SourceRefs, v.MinGrade = true, o.Name, attrs, refs, o.MinGrade
	return nil
}

// ErrNoRecords is what a record of runs that cannot read the stored records that stand under objects answers.
func ErrNoRecords() error {
	return kernel.Errorf(kernel.CodeInternal, "the record of runs cannot read the records that stand under objects")
}
