package pgingest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What a source applied is its own definition set, so a change of one source's definitions makes only the sources it reaches compute everything
// (ADR-0235). Every helper here starts with pss, so that none meets a name of another test file of this folder; they declare no method.

const pssRacks = `{"id":"src_pss_racks","name":"racks","adapter":"file","datasets":[
 {"id":"ds_rk","name":"the racks","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]}]}`

const pssRacksMapping = `{"feeds":[
 {"id":"f_rk","dataset":"ds_rk","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"rack_id"}],
  "identity":[{"components":[{"property":"asset_tag","column":"rack_id"}],"priority":1}]}]}`

const pssVMs = `{"id":"src_pss_vms","adapter":"file","datasets":[
 {"id":"ds_vm","parser":"csv","natural_key":["uuid"],"columns":[{"name":"uuid"}]}]}`

const pssVMsMapping = `{"feeds":[
 {"id":"f_vm","dataset":"ds_vm","object_type":"VirtualMachine","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"uuid"}],
  "identity":[{"scheme":"vm_instance_uuid","column":"uuid","priority":1}]}]}`

var (
	pssTextsRacks = pgiTexts{"ds_rk": "rack_id,tag\n" + idnJoin("RA,RK1", "RB,RK2")}
	pssTextsVMs   = pgiTexts{"ds_vm": "uuid\n" + idnJoin("u1", "u2")}
)

// pssRun runs the texts of the source by its server at the n-th time, opened as the service opens it: with the set of the source.
func pssRun(v *flwServer, t *testing.T, texts pgiTexts, n int) ingest.RunLease {
	t.Helper()
	v.clock.Set(grdAt(n))
	l, err := v.s.e.st.OpenRun(v.s.e.ctx, ingest.RunOpen{KG: v.s.kg.ID, Source: v.s.plan.Source.ID, Owner: v.owner, Term: 60e9,
		DefinitionSet: v.plans.DefinitionSet(), SourceSet: v.plans.SourceSet(v.s.ref.SrcNo)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := flwFlowOf(v, texts).Run(v.s.e.ctx, l, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run %d of %s ended at %+v: %v", n, v.s.plan.Source.ID, res.End, err)
	}
	return l
}

// pssFull is whether a run read its marks as set changed and computed everything.
func pssFull(s *rdfSetup, t *testing.T, l ingest.RunLease) string {
	t.Helper()
	full := grdCounts(s, t, l.No, "identify,full")
	if full == "" {
		full = "false"
	}
	return fmt.Sprintf("set_changed=%s full=%s", grdCounts(s, t, l.No, "marks,set_changed"), full)
}

// [REQ-1360] [REQ-1361] [REQ-1362]
func TestPssTheSourceWhoseDefinitionsChangedComputesEverythingAndTheOneItDoesNotReachDoesNotAndALabelIsNoChange(t *testing.T) {
	racks, vms := pgiPlan(t, pssRacks, pssRacksMapping), pgiPlan(t, pssVMs, pssVMsMapping)
	a := rdfNew(t, racks)
	b := &rdfSetup{e: a.e, kg: a.kg, plan: vms, ref: a.e.attach(t, a.kg, vms)}
	serve := func(rk, vm *ingest.Plan) (*flwServer, *flwServer) {
		plans := map[int64]*ingest.Plan{a.ref.SrcNo: rk, b.ref.SrcNo: vm}
		return flwServerOf(a, t, "server-a", plans), flwServerOf(b, t, "server-b", plans)
	}
	va, vb := serve(racks, vms)
	if l := pssRun(va, t, pssTextsRacks, 0); pssFull(a, t, l) != "set_changed=false full=true" {
		t.Errorf("the first apply of the racks: %s", pssFull(a, t, l))
	}
	pssRun(vb, t, pssTextsVMs, 1)
	// nothing changed: neither computes everything
	if l := pssRun(va, t, pssTextsRacks, 2); pssFull(a, t, l) != "set_changed=false full=false" {
		t.Errorf("the racks again: %s", pssFull(a, t, l))
	}
	// a label: the name of the source and of its dataset, the id of the mapping
	relabeled := pgiPlan(t, strings.NewReplacer(`"name":"racks"`, `"name":"the rack ledger"`, `"name":"the racks"`, `"name":"racks of a hall"`).Replace(pssRacks),
		strings.Replace(pssRacksMapping, `{"feeds"`, `{"id":"map_racks","feeds"`, 1))
	va, vb = serve(relabeled, vms)
	if l := pssRun(va, t, pssTextsRacks, 3); pssFull(a, t, l) != "set_changed=false full=false" {
		t.Errorf("the racks with other labels: %s", pssFull(a, t, l))
	}
	// the mapping of the racks changes: the racks compute everything, the virtual machines, which nothing of it reaches, do not
	changed := pgiPlan(t, pssRacks, strings.Replace(pssRacksMapping, `"declared"`, `"observed"`, 1))
	va, vb = serve(changed, vms)
	lv := pssRun(vb, t, pssTextsVMs, 4)
	if pssFull(b, t, lv) != "set_changed=false full=false" {
		t.Errorf("the virtual machines after a mapping of the racks changed: %s", pssFull(b, t, lv))
	}
	l := pssRun(va, t, pssTextsRacks, 5)
	if pssFull(a, t, l) != "set_changed=true full=true" {
		t.Errorf("the racks after their mapping changed: %s", pssFull(a, t, l))
	}
	// and the racks have applied the new set: the next run is of an unchanged source
	if l6 := pssRun(va, t, pssTextsRacks, 6); pssFull(a, t, l6) != "set_changed=false full=false" {
		t.Errorf("the racks again after the set was applied: %s", pssFull(a, t, l6))
	}
	// the set a source applied is its own, and the set of the bundle that the sources of the KG share is kept as it was
	if got := a.e.text(t, `SELECT count(DISTINCT counts ->> 'applied_set') || ' ' || count(*) FROM `+pgschema.TableSyncRun+` WHERE stage = 'succeeded' AND run_no IN (`+
		fmt.Sprintf("%d, %d", l.No, lv.No)+`)`); got != "2 2" {
		t.Errorf("the runs applied sets %s, wanted two of their own", got)
	}
	if got := a.e.text(t, `SELECT count(DISTINCT applied_definition_set) FROM `+pgschema.TableSourceState); got != "1" {
		t.Errorf("the sources applied %s sets of the bundle, wanted the one they share", got)
	}
}

// [REQ-1360]
func TestPssARunOfASourceThatAppliedBeforeTheSetsOfSourcesIsOfUnchangedDefinitionsAndIsNotStoppedAndNotComputedWhole(t *testing.T) {
	racks := pgiPlan(t, pssRacks, pssRacksMapping)
	a := rdfNew(t, racks)
	v := flwServerOf(a, t, "server-a", nil)
	// the form of a run of the program before: opened with the set of the bundle only, so that no set of its source was kept
	if _, res := grdGo(v, t, pssTextsRacks, grdAt(0), nil); res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run before: %+v", res.End)
	}
	if got := a.e.text(t, `SELECT count(*) FROM `+pgschema.TableSyncRun+` WHERE counts ? 'applied_set'`); got != "0" {
		t.Fatalf("the run before kept a set of its source: %s", got)
	}
	// the definitions are the same: the service does not stop it, it does not compute everything, and it keeps the set of its source
	v.guard = prkService(a, t)
	l := pssRun(v, t, pssTextsRacks, 1)
	if got := pssFull(a, t, l); got != "set_changed=false full=false" {
		t.Errorf("the first run by the sets of sources: %s", got)
	}
	if got := a.e.text(t, `SELECT count(*) FROM `+pgschema.TableSyncRun+` WHERE counts ? 'applied_set'`); got != "1" {
		t.Errorf("the run kept %s sets of its source", got)
	}
	// other definitions: the bundle is another one, so the source computes everything as it did
	changed := pgiPlan(t, pssRacks, strings.Replace(pssRacksMapping, `"declared"`, `"observed"`, 1))
	v = flwServerOf(a, t, "server-a", map[int64]*ingest.Plan{a.ref.SrcNo: changed})
	v.guard = prkService(a, t, ingest.GuardDefinitionsChanged)
	if l := pssRun(v, t, pssTextsRacks, 2); pssFull(a, t, l) != "set_changed=true full=true" {
		t.Errorf("the run of other definitions: %s", pssFull(a, t, l))
	}
}
