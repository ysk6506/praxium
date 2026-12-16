package graph

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// A registry with a confidential property of an organisation on the server (the standard model has none), for the tests of the rekey.
const rekeyAttr = model.OrgNumberBase + 7

func rekeyRegistry(t *testing.T) *model.Registry {
	t.Helper()
	id, err := kernel.ParseID[model.PropertyKind]("pr.org.physical_server.rekey_secret")
	if err != nil {
		t.Fatal(err)
	}
	vt, err := kernel.ParseID[model.ValueTypeKind]("vt.string")
	if err != nil {
		t.Fatal(err)
	}
	prop := model.Property{ID: id, AttrNo: rekeyAttr, Name: "org.rekey_secret", ValueType: vt, ChangeClass: model.ChangeSlow, Sensitivity: model.SensitivityConfidential}
	base := mustFixture(t).Reg
	reg, errs := model.ComposeRegistry(base.Definitions(), []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{prop})})
	if len(errs) > 0 {
		t.Fatalf("the model with a confidential property: %v", errs)
	}
	return reg
}

// secretServers is a world with servers, some holding a confidential value.
func secretServers(u *unit, withSecret []string, without []string) Batch {
	b := u.fx.World(1, 1, 0)
	for _, serial := range withSecret {
		s := u.fx.Server(serial, "M1")
		s.Attrs[rekeyAttr] = fact("secret-of-" + serial)
		b.Objects = append(b.Objects, s)
	}
	for _, serial := range without {
		b.Objects = append(b.Objects, u.fx.Server(serial, "M2"))
	}
	return b
}

// [REQ-1603]
func TestRekeyMovesOnlyTheRowsWithAConfidentialValueAndTellsNoChange(t *testing.T) {
	u := newUnit(t, rekeyRegistry(t), Options{ChunkRows: 2})
	legacy := NewLegacyKeyProvider()
	first, err := NewApplier(u.store, u.fx.Reg, legacy, u.a.clock, u.a.ids, Options{Semantic: 1, ChunkRows: 2})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := first.Acquire(u.ctx, u.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Apply(u.ctx, u.kg.ID, lease, secretServers(u, []string{"S1", "S2", "S3"}, []string{"P1", "P2"})); err != nil {
		t.Fatal(err)
	}
	before := map[ObjectID]ObjectRow{}
	for id, row := range u.store.objects {
		before[id] = row.Clone()
	}
	writes := len(u.store.writes)
	headBefore := u.store.head.Clone()

	install := NewTestKeyProvider("installation key")
	moving, err := NewApplier(u.store, u.fx.Reg, install, u.a.clock, u.a.ids, Options{Semantic: 1, ChunkRows: 2})
	if err != nil {
		t.Fatal(err)
	}
	res, err := moving.Rekey(u.ctx, u.kg.ID, lease, legacy)
	if err != nil {
		t.Fatal(err)
	}
	if res.Objects != 3 || res.Links != 0 || !res.Changed() || res.Chunks != 2 {
		t.Fatalf("rekey of 3 rows in chunks of 2 = %+v", res)
	}
	moved := 0
	for id, row := range u.store.objects {
		old := before[id]
		_, secret := row.Attrs[rekeyAttr]
		switch {
		case secret && row.ContentHash == old.ContentHash:
			t.Errorf("%s holds a confidential value and kept its hash", row.Name)
		case !secret && row.ContentHash != old.ContentHash:
			t.Errorf("%s holds none and its hash changed", row.Name)
		case secret:
			moved++
		}
		if fmt.Sprint(row.Attrs) != fmt.Sprint(old.Attrs) || row.Name != old.Name || row.MinGrade != old.MinGrade {
			t.Errorf("%s: the rekey changed what the row says", row.Name)
		}
	}
	if moved != 3 {
		t.Errorf("%d rows moved, want 3", moved)
	}
	for _, w := range u.store.writes[writes:] {
		if len(w.Entries) != 0 || len(w.Light) != 0 || len(w.Volatile) != 0 {
			t.Errorf("a chunk of the rekey tells a change: %+v", w.Entries)
		}
		if w.Batch == nil || w.Batch.Kind != BatchSync || w.Batch.SourceID != "" {
			t.Errorf("batch of a chunk: %+v", w.Batch)
		}
	}
	if err := moving.Verify(u.ctx, u.kg.ID); err != nil {
		t.Errorf("the graph hash the rekey kept is not the one the rows give under the new key: %v", err)
	}
	wantCode(t, "the old key against the moved rows", first.Verify(u.ctx, u.kg.ID), CodeHashMismatch)
	if u.store.head.Hash.Equal(headBefore.Hash) || u.store.head.Hash.Rows != headBefore.Hash.Rows {
		t.Errorf("the graph hash must change, and so must no count of rows")
	}

	again, err := moving.Rekey(u.ctx, u.kg.ID, lease, legacy)
	if err != nil || again.Changed() || again.Objects != 0 || again.Links != 0 {
		t.Errorf("a rekey that is run again moves nothing: %+v %v", again, err)
	}
}

// [REQ-1603]
func TestRekeyStopsAtARowThatIsNeitherOfTheTwoKeysAndMovesNothing(t *testing.T) {
	u := newUnit(t, rekeyRegistry(t), Options{})
	legacy := NewLegacyKeyProvider()
	first, err := NewApplier(u.store, u.fx.Reg, legacy, u.a.clock, u.a.ids, Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := first.Acquire(u.ctx, u.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Apply(u.ctx, u.kg.ID, lease, secretServers(u, []string{"S1", "S2"}, nil)); err != nil {
		t.Fatal(err)
	}
	id := u.fx.ServerID("S2")
	row := u.store.objects[id]
	row.ContentHash[0] ^= 0xff
	u.store.objects[id] = row
	writes := len(u.store.writes)
	moving, err := NewApplier(u.store, u.fx.Reg, NewTestKeyProvider("installation key"), u.a.clock, u.a.ids, Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, err = moving.Rekey(u.ctx, u.kg.ID, lease, legacy)
	wantCode(t, "a row whose hash is of no key", err, CodeHashMismatch)
	if !strings.Contains(err.Error(), id.String()) || len(u.store.writes) != writes {
		t.Errorf("the error names the row and nothing is written: %v, %d writes after", err, len(u.store.writes)-writes)
	}
}
