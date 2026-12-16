package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// trlOtherMadeServer puts a server with a management address into the KG main as another source made it: what a trial of src_api overlaps with.
func (s *trlServer) trlOtherMadeServer(t *testing.T, dsn, address string) graph.ObjectID {
	t.Helper()
	ctx := context.Background()
	models, err := pgstore.StandardModels(false)
	if err != nil {
		t.Fatal(err)
	}
	st, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Models: models, LeaseClock: pgstore.LeaseClockCaller})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	kg, err := st.GetKG(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	app, err := graph.NewApplier(st, fx.Reg, graph.NewTestKeyProvider("trl-other"), clock, kernel.NewRandomIDs(kernel.NewSeededRng(9)), graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := app.Acquire(ctx, kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	o := fx.Server("SN-OTHER", "")
	o.Key = []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.physical_server.system_uuid", Value: "uuid-other"}}
	o.Attrs = map[int]graph.Attr{29: {Value: address, Grade: model.GradeFact, Basis: model.BasisConfigured}}
	o.SourceRefs = []string{"src_other/ds_other/1"}
	if _, err := app.Apply(ctx, kg.ID, lease, graph.Batch{Objects: []graph.ObjectUpsert{o}}); err != nil {
		t.Fatal(err)
	}
	id, err := graph.NewObjectID(o.Type, o.Key)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// [REQ-1708]
// A trial whose run would make a server with the management address of a server another source made lists it among its possible overlaps, with the type, the likeliness,
// the kinds of the evidence, the sources and the name read now; the address itself is nowhere in the answer, and the server the source made alone is not listed.
func TestTrlATrialListsTheServersItWouldMakeThatAnotherSourceMadeToo(t *testing.T) {
	s := trlUp(t, false, "viewer,editor,operator")
	rows := `{"asset_id":"a1","serial_number":"SN-1","manufacturer":"Acme","ip":"192.0.2.50"}` + "\n" + `{"asset_id":"a2","serial_number":"SN-2","manufacturer":"Acme","ip":"192.0.2.51"}` + "\n"
	s.src.rows.Store(&rows)
	s.trlFirstRun(t)
	other := s.trlOtherMadeServer(t, s.dsn, "192.0.2.50")

	// the candidate reads one more column, keys the servers by their asset and says their address: both would be new objects, and one has the address the other source's server has
	feed := `{"id":"f_src_api","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"system_uuid","column":"asset_id"},{"attribute":"primary_address","column":"ip"}],
	  "identity":[{"components":[{"property":"system_uuid","column":"asset_id"}],"priority":1}]}`
	wider := strings.Replace(srkHTTPSource("src_api", s.base, "sec_api"), `{"name":"manufacturer"}]`, `{"name":"manufacturer"},{"name":"ip"}]`, 1)
	item := `{"kind":"source","name":"src_api","body":` + wider + `},{"kind":"mapping","name":"src_api","body":` + impMapping("src_api", feed) + `}`
	id, a := s.trlStart(t, "trl-key-ov-1", trlBody(item, ""))
	if id == "" {
		t.Fatalf("a start: %d %s", a.status, a.text)
	}
	done := s.trlAwait(t, id)
	data := irAtMap(done.doc, "data")
	if data["stage"] != "succeeded" {
		t.Fatalf("a trial that succeeded: %s", done.text)
	}
	list, _ := data["possible_overlaps"].([]any)
	if len(list) != 1 || data["possible_overlaps_total"] != 1.0 || data["possible_overlaps_hidden_total"] != 0.0 || data["possible_overlaps_truncated"] != false {
		t.Fatalf("the overlaps: %s", done.text)
	}
	item1 := list[0].(map[string]any)
	if item1["type"] != "PhysicalServer" || item1["existing_object_id"] != other.String() || item1["verdict"] != "possibly_same" || item1["existing_name"] == "" ||
		irwAt(item1, "evidence_kinds").([]any)[0] != "management_address" || irwAt(item1, "existing_source_ids").([]any)[0] != "src_other" {
		t.Errorf("an overlap: %v", item1)
	}
	for _, secret := range []string{"192.0.2.50", "192.0.2.51"} {
		if strings.Contains(done.text, secret) {
			t.Errorf("the answer holds a value of the evidence: %s", done.text)
		}
	}
	a = s.irwCall(t, http.MethodGet, "/v1/trial-ingests", "", "")
	if l, _ := irwAt(a.doc, "data").([]any); len(l) != 1 || irwAt(l[0], "possible_overlaps_total") != 1.0 || len(irwAt(l[0], "possible_overlaps").([]any)) != 0 {
		t.Errorf("the list shows how many and none of them: %s", a.text)
	}
	s.trlNoSchemas(t)
}
