package httpapi_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The possible overlaps of a trial as a caller reads them (ADR-0242 decision 6, REQ-1708). The trial keeps ids and kinds and no name; the caller sees an overlap when it reads the
// object of the KG it overlaps, with the name it reads now, and counts the others in hidden_total.

// overlapTrial is a trial that succeeded with two overlaps: with a server and with a rack of the world, and one more it found and did not list.
func overlapTrial(t *testing.T) *trFake {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{"total": 3, "truncated": true, "items": []any{
		map[string]any{"type": "PhysicalServer", "trial_ref": "ob_new_1", "existing_object_id": fx.ServerID("SN-000001").String(), "verdict": "possibly_same", "score": 0.7,
			"evidence_kinds": []string{"management_address"}, "existing_source_ids": []string{"src_inventory", "src_hidden"}},
		map[string]any{"type": "Rack", "trial_ref": "ob_new_2", "existing_object_id": fx.RackID(fx.SiteID("S00"), "R00").String(), "verdict": "same", "score": 0.9,
			"evidence_kinds": []string{"serial_number"}, "existing_source_ids": []string{"src_inventory"}},
	}}
	raw, _ := json.Marshal(doc)
	f := trNewFake()
	tr := trSample(1, "test-user", "succeeded")
	tr.KG, tr.Overlaps = "main", raw
	f.trials[1] = tr
	return f
}

func overlapsOf(t *testing.T, w *kgWorld) map[string]any {
	t.Helper()
	r := w.get("/v1/trial-ingests/T-000001")
	if r.status != 200 {
		t.Fatalf("the trial: %d %s", r.status, r.body)
	}
	if err := contractValidator(t).ValidateResponse("GET", "/v1/trial-ingests/{trial_id}", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Errorf("the answer does not fit the contract: %v: %s", err, r.body)
	}
	return r.json(t)["data"].(map[string]any)
}

// [REQ-1708]
// A caller who inspects the source and reads the whole KG sees both overlaps with the names it reads now; one who does not inspect the source sees none and has them all
// counted. The total and the cut are the same for both. (What a caller who reads some objects only sees is tested in kgread.)
func TestTheOverlapsOfATrialAreCutToWhatTheCallerReads(t *testing.T) {
	whole := newKGWorldForTrials(t, overlapTrial(t), kgOptions{}, access.RoleEditor)
	d := overlapsOf(t, whole)
	items := d["possible_overlaps"].([]any)
	if len(items) != 2 || d["possible_overlaps_total"] != 3.0 || d["possible_overlaps_truncated"] != true || d["possible_overlaps_hidden_total"] != 0.0 {
		t.Fatalf("a caller who reads the whole KG: %+v", d)
	}
	first := items[0].(map[string]any)
	if first["existing_name"] == "" || first["existing_name"] == nil || first["verdict"] != "possibly_same" || len(first["existing_source_ids"].([]any)) == 0 {
		t.Errorf("an item: %+v", first)
	}

	// an editor whose grant is of another source does not inspect this one
	at := time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)
	other := &grStore{clock: kernel.NewManualClock(at.Add(time.Hour)), grants: []access.Grant{{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: access.RoleEditor,
		MaxGrade: access.GradeOpen, Scope: access.Scope{Members: []access.Member{{Kind: access.MemberSource, ID: "src_other"}}}, GrantedBy: "root", GrantedAt: at}}}
	d = overlapsOf(t, newKGWorldForTrials(t, overlapTrial(t), kgOptions{grants: other}, access.RoleEditor))
	if len(d["possible_overlaps"].([]any)) != 0 || d["possible_overlaps_hidden_total"] != 2.0 || d["possible_overlaps_total"] != 3.0 {
		t.Errorf("a caller who does not inspect the source: %+v", d)
	}
}

func newKGWorldForTrials(t *testing.T, svc httpapi.TrialIngests, opts kgOptions, roles ...access.Role) *kgWorld {
	t.Helper()
	opts.trials = svc
	return buildKGWorld(t, opts, roles...)
}
