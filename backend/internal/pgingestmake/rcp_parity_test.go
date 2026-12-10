package pgingestmake

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"reflect"
	"sort"
	"testing"
	"time"
)

// rcpOld is the objects of the old pipeline's KG, by id, and the ids it has made.
func rcpOld(t *testing.T, r ingest.Runner, kg graph.KGID, ids []string) map[string]graph.ObjectRow {
	t.Helper()
	snap, err := r.Store.Snapshot(context.Background(), graph.ReadPoint{KG: kg, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]graph.ObjectRow{}
	for _, id := range ids {
		oid, err := kernel.ParseID[graph.ObjectKind](id)
		if err != nil {
			t.Fatal(err)
		}
		if row, ok, err := snap.Object(context.Background(), oid); err != nil {
			t.Fatal(err)
		} else if ok {
			out[id] = row
		}
	}
	return out
}

// rcpAllIDs is every object id the old KG has now.
func rcpAllIDs(t *testing.T, r ingest.Runner, kg graph.KGID, made map[string]bool) []string {
	t.Helper()
	snap, err := r.Store.Snapshot(context.Background(), graph.ReadPoint{KG: kg, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	all, err := snap.ScanObjects(context.Background(), graph.ObjectID{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range all {
		made[o.ID.String()] = true
	}
	var out []string
	for id := range made {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func rcpJSON(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return v
}

// rcpWithoutTime is a document of attributes without the time each was seen (not hashed).
func rcpWithoutTime(doc any) any {
	m, _ := doc.(map[string]any)
	out := map[string]any{}
	for no, v := range m {
		e, _ := v.(map[string]any)
		cp := map[string]any{}
		for k, x := range e {
			if k != "t" {
				cp[k] = x
			}
		}
		out[no] = cp
	}
	return out
}

// rcpDiff says how the staged row of an object differs from the row the old pipeline made of it: the names of the parts.
func rcpDiff(t *testing.T, old graph.ObjectRow, got rcpObject) []string {
	t.Helper()
	var out []string
	if old.Name != got.Name {
		out = append(out, "name")
	}
	if g, _ := graph.GradeNo(old.MinGrade); g != got.Grade {
		out = append(out, "grade")
	}
	oldDoc, err := graph.EncodeAttrs(old.Attrs)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rcpWithoutTime(rcpJSON(t, oldDoc)), rcpWithoutTime(rcpJSON(t, []byte(got.Doc)))) {
		out = append(out, "doc")
	} else if !reflect.DeepEqual(rcpJSON(t, oldDoc), rcpJSON(t, []byte(got.Doc))) {
		out = append(out, "source_time")
	}
	oldRefs, err := graph.EncodeRefs(old.SourceRefs)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rcpJSON(t, oldRefs), rcpJSON(t, []byte(got.SourceRefs))) {
		out = append(out, "source_refs")
	}
	if old.ContentHash.String() != got.Content {
		out = append(out, "content_hash")
	}
	return out
}

// rcpRunAt gives a capture to the old pipeline and to the new flow (up to the computation of the objects, with the time of the run as the
// time the values were seen) and gives the old objects and the staged ones.
func rcpRunAt(t *testing.T, o *pgingestrig.RcpOldPipeline, s *pgingestrig.RdfSetup, texts pgingestrig.PgiTexts, at time.Time) (map[string]graph.ObjectRow, map[string]rcpObject, ingest.RecomputeCounts, ingest.RunLease) {
	t.Helper()
	for name, text := range texts {
		o.Fetch.Text[name] = text
	}
	o.Clock.Set(at)
	if _, err := o.Runner.Run(context.Background(), o.Plan, o.Kg.ID); err != nil {
		t.Fatalf("the old run: %v", err)
	}
	l, _ := pgingestrig.IdnPipeline(s, t, texts, at, 0)
	pgingestrig.RcpExpand(s, t, l, false)
	start := pgingestrig.RcpStart(s, 0, 0)
	start.Seen = at.UTC().Format(time.RFC3339)
	counts, err := ingest.RunRecompute(s.E.Ctx, s.E.St, l, start, ingest.NewObjectComputer(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan}, pgingestrig.RcpHasher(t, s), start))
	if err != nil {
		t.Fatal(err)
	}
	return rcpOld(t, o.Runner, o.Kg.ID, rcpAllIDs(t, o.Runner, o.Kg.ID, o.Made)), rcpStaged(s, t), counts, l
}

// rcpKnownDifferences is where the staged row may differ from the one of the old pipeline, by the part of the row and the case that is
// the reason, each a row of the table of the differences in the ADR (the number is the row of the table).
var rcpKnownDifferences = map[string]string{
	// row 1 of the table of the ADR: the old pipeline keeps the time the value was first seen; the new flow writes the time of the run
	"source_time": "the time a value was seen is the time of the run that computes it (it is not hashed)",
}

// [REQ-934]
func TestRcpTheStagedObjectsAreTheOnesTheOldPipelineMakesFromTheSameCaptures(t *testing.T) {
	o := pgingestrig.RcpOldNew(t, idnMoreSource, idnMoreMapping)
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, idnMoreSource, idnMoreMapping))
	compared, differing := 0, map[string][]string{}
	for n, st := range idnMoreSteps() {
		at := pgingestrig.RdfT0.Add(time.Duration(n) * 13 * time.Hour)
		old, staged, counts, l := rcpRunAt(t, o, s, pgingestrig.PgiTexts{"ds_a": idnMoreTexts(st.a, true), "ds_b": idnMoreTexts(st.b, false)}, at)
		for ref, got := range staged {
			row, ok := old[ref]
			if !ok {
				t.Errorf("step %d: the object %s is staged and the old pipeline has no such object", n, ref)
				continue
			}
			compared++
			if d := rcpDiff(t, row, got); len(d) > 0 {
				differing[fmt.Sprintf("step %d %s", n, ref)] = d
				oldDoc, _ := graph.EncodeAttrs(row.Attrs)
				t.Logf("step %d %s %v\n old name=%q doc=%s refs=%v\n new name=%q doc=%s refs=%s", n, ref, d, row.Name, oldDoc, row.SourceRefs, got.Name, got.Doc, got.SourceRefs)
			}
		}
		if counts.Objects != len(staged) {
			t.Errorf("step %d: the report says %d objects and %d are staged", n, counts.Objects, len(staged))
		}
		pgingestrig.RcpApply(s, t)
		s.RdfSettle(t, l)
	}
	if compared == 0 {
		t.Fatal("no object was compared")
	}
	for where, parts := range differing {
		for _, p := range parts {
			if _, known := rcpKnownDifferences[p]; !known {
				t.Errorf("%s differs in %s from the old pipeline, and the ADR has no row for it", where, p)
			}
		}
	}
}
