package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/devauth"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// openNumbers are the numbers of the organization properties that the open branches of the folder hold, sorted.
func openNumbers(t *testing.T, dir string, d deps) []int {
	t.Helper()
	desk := &itemsDesk{dir: dir, d: d}
	st, unlock, err := desk.lockedState()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	open, err := st.svc.Branches(context.Background(), definitions.BranchOpen)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, b := range open {
		for _, e := range b.Entries {
			if e.Kind != model.OverlayKind || e.Op == definitions.OpRemove {
				continue
			}
			o, err := model.ParseOverlay(e.Body)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range o.Properties {
				out = append(out, p.AttrNo)
			}
		}
	}
	sort.Ints(out)
	return out
}

// [REQ-1344] [ADR-0232] Overlays of proposals that are open at the same time are given different numbers for their new properties: the counter of the ledger is
// raised only when a proposal is merged, so the second one used to be given the number of the first (and the merge check refused one of them). A number an open
// proposal holds is not given again, and the numbers of what is stored stay.
func TestKdsOpenProposalsOfOverlaysDoNotTakeTheSameNumber(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	authn, err := devauth.New(devauth.Config{Mode: devauth.ModeDevelopment, Token: fakeToken,
		Roles: []access.Role{access.RoleViewer, access.RoleEditor, access.RoleApprover, access.RoleModelSteward}})
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	d := deps{clock: clock, ids: kernel.NewSequentialIDs()}
	dir := filepath.Join(t.TempDir(), "defs")
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: authn, Clock: clock, IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.DiscardHandler), Version: "test",
		Changes: changesDesk{dir: dir, d: d, records: &recordsHolder{}}, DefinitionKinds: kindsDesk{dir: dir, d: d}, SoloApproval: true})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	kdsSeed(t, dir, d)
	s := &kdsServer{t: t, handler: srv.Handler()}

	// a new scope key is R3, so each proposal stays open for review and nothing is merged
	for i, doc := range []string{
		`{"type":"PhysicalServer","properties":[{"name":"org.domain_label","value_type":"string","scope_key":true}]}`,
		`{"type":"Site","properties":[{"name":"org.site_label","value_type":"string","scope_key":true}]}`,
		`{"type":"Rack","properties":[{"name":"org.rack_label","value_type":"string","scope_key":true},{"name":"org.rack_owner","value_type":"string","scope_key":true}]}`,
	} {
		if st, out, _ := s.call("POST", "/v1/type-overlays", doc); st != 202 || kdsData(out)["state"] != "in_review" {
			t.Fatalf("proposal %d stays open: %d %v", i+1, st, out)
		}
	}
	base := model.OrgNumberBase
	got := openNumbers(t, dir, d)
	want := []int{base, base + 1, base + 2, base + 3}
	if len(got) != len(want) {
		t.Fatalf("the numbers the open proposals hold: %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("the numbers the open proposals hold: %v, want %v", got, want)
		}
	}
}
