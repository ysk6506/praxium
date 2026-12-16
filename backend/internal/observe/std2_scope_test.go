package observe_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The standard model declares no row scope key (ADR-0243). An organisation declares its own through an overlay: a property of its own
// (org.project_scope) flagged as a scope key on the types it names, filled from the project code its sources give. A person who is
// granted one project then reads the jobs and the demand requests of that project only, and nothing of the types that have no scope key.

func scopedByOverlay(t *testing.T) *model.Registry {
	t.Helper()
	std, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	var overlays []model.Overlay
	for i, target := range []string{"ot.job", "ot.demand_request"} {
		p := model.Property{ID: mustID[model.PropertyKind](t, "pr.org."+target[3:]+".project_scope"), AttrNo: model.OrgNumberBase + i, Name: "org.project_scope",
			ValueType: mustID[model.ValueTypeKind](t, "vt.string"), ChangeClass: model.ChangeSlow, ScopeKey: true}
		overlays = append(overlays, model.NewOverlay(model.TargetObjectType, target, []model.Property{p}))
	}
	reg, errs := model.ComposeRegistry(std, overlays)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	return reg
}

func TestV2OrganisationScopesJobsAndDemandRequestsByProjectThroughAnOverlay(t *testing.T) {
	reg := scopedByOverlay(t)
	s := newSynthWith(t, reg)
	sched := s.obj("Scheduler", "scope-sched", nil, map[string]any{"scheduler_family": "hpc_batch", "scheduler_kind": "slurm"})
	byName := map[string]graph.ObjectID{}
	for _, c := range []struct{ name, project string }{{"job-a1", "proj-a"}, {"job-a2", "proj-a"}, {"job-b1", "proj-b"}} {
		byName[c.name] = s.obj("Job", c.name, map[string]graph.ObjectID{"lt.managed_by": sched}, map[string]any{"job_kind": "batch", "org.project_scope": c.project})
	}
	byName["job-none"] = s.obj("Job", "job-none", map[string]graph.ObjectID{"lt.managed_by": sched}, map[string]any{"job_kind": "batch"})
	byName["req-a"] = s.obj("DemandRequest", "req-a", nil, map[string]any{"purpose": "training", "org.project_scope": "proj-a"})
	byName["req-b"] = s.obj("DemandRequest", "req-b", nil, map[string]any{"purpose": "training", "org.project_scope": "proj-b"})
	byName["srv"] = s.obj("PhysicalServer", "scope-srv", nil, nil)
	s.apply()

	// the grant of one project: every type that has the scope key, the objects of project A only
	rs := model.NewRowScope(reg, []model.ScopeRule{{Conditions: map[string][]string{"org.project_scope": {"proj-a"}}}})
	ctx := context.Background()
	snap, err := s.st.Snapshot(ctx, graph.ReadPoint{KG: s.kg, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	for name, id := range byName {
		row, ok, err := snap.Object(ctx, id)
		if err != nil || !ok {
			t.Fatalf("object %s: %v", name, err)
		}
		ot, _ := reg.ObjectTypeByNo(row.TypeNo)
		var values []*string
		for _, no := range reg.ScopeSlots(ot.ID) {
			var v *string
			if x, ok := row.Attrs[no].Value.(string); ok {
				v = &x
			}
			values = append(values, v)
		}
		if rs.Allows(row.TypeNo, values) {
			seen = append(seen, name)
		}
	}
	s.want("what a person with project A reads", sorted(seen), "job-a1", "job-a2", "req-a")
	if ot, _ := reg.ObjectTypeByName("PhysicalServer"); rs.Covers(ot.TypeNo) {
		t.Error("a type with no scope key is covered by a grant of a project")
	}
	if ot, _ := reg.ObjectTypeByName("Job"); rs.Whole(ot.TypeNo) {
		t.Error("the grant of a project covers the jobs whole")
	}
}

// mustID reads an identifier the test writes by hand.
func mustID[K any](t *testing.T, s string) kernel.ID[K] {
	t.Helper()
	id, err := kernel.ParseID[K](s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
