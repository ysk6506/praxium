package graph

import (
	"context"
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

// chunkCutOff is a store that refuses the chunk after the n-th it was given, as a server that stops between two chunks does.
type chunkCutOff struct {
	Store
	left int
}

func (s *chunkCutOff) ApplyChunk(ctx context.Context, w ChunkWrite) error {
	if s.left == 0 {
		return kernel.Errorf(kernel.CodeInternal, "the server stopped")
	}
	s.left--
	return s.Store.ApplyChunk(ctx, w)
}

// [REQ-1893]
// A rekey that is cut off between two chunks leaves its apply half done, which no reader sees, and the rekey run again takes it up: it writes the rows that are left as
// the chunks after the written ones, closes the apply and leaves every row on the new key.
func TestRekeyThatWasCutOffBetweenTwoChunksIsTakenUpAgain(t *testing.T) {
	u := newUnit(t, rekeyRegistry(t), Options{ChunkRows: 1})
	legacy := NewLegacyKeyProvider()
	first, err := NewApplier(u.store, u.fx.Reg, legacy, u.a.clock, u.a.ids, Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := first.Acquire(u.ctx, u.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Apply(u.ctx, u.kg.ID, lease, secretServers(u, []string{"S1", "S2", "S3"}, nil)); err != nil {
		t.Fatal(err)
	}
	readable := u.store.head.ReadableThrough
	cut, err := NewApplier(&chunkCutOff{Store: u.store, left: 1}, u.fx.Reg, NewTestKeyProvider("installation key"), u.a.clock, u.a.ids, Options{Semantic: 1, ChunkRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cut.Rekey(u.ctx, u.kg.ID, lease, legacy); err == nil {
		t.Fatal("the cut-off rekey did not fail")
	}
	if h := u.store.head; !h.Open() || !strings.HasPrefix(h.ApplyID, rekeyApplyPrefix+"-") || h.ReadableThrough != readable {
		t.Fatalf("the head after the cut-off: %+v", h)
	}
	moving, err := NewApplier(u.store, u.fx.Reg, NewTestKeyProvider("installation key"), u.a.clock, u.a.ids, Options{Semantic: 1, ChunkRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	res, err := moving.Rekey(u.ctx, u.kg.ID, lease, legacy)
	if err != nil || res.Objects != 2 || !res.Changed() {
		t.Fatalf("the rekey taken up again = %+v, %v", res, err)
	}
	if h := u.store.head; h.Open() || h.ReadableThrough != h.AppliedSeq {
		t.Errorf("the head after the rekey that was taken up: %+v", h)
	}
	if err := moving.Verify(u.ctx, u.kg.ID); err != nil {
		t.Errorf("the rows are not all on the new key: %v", err)
	}
	if again, err := moving.Rekey(u.ctx, u.kg.ID, lease, legacy); err != nil || again.Objects != 0 {
		t.Errorf("a rekey run once more moves nothing: %+v %v", again, err)
	}
}

// [REQ-1604]
// The known limit of ADR-0244: rows that were hashed with the old key, as a backup taken before the rekey holds them, cannot be taken
// back with the new one. The restore stops on the hash.
func TestARestoreOfRowsHashedWithTheOldKeyStopsUnderTheNewOne(t *testing.T) {
	u := newUnit(t, rekeyRegistry(t), Options{ChunkRows: 2})
	first, err := NewApplier(u.store, u.fx.Reg, NewLegacyKeyProvider(), u.a.clock, u.a.ids, Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := first.Acquire(u.ctx, u.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Apply(u.ctx, u.kg.ID, lease, secretServers(u, []string{"S1"}, []string{"P1"})); err != nil {
		t.Fatal(err)
	}
	moved, err := NewApplier(u.store, u.fx.Reg, NewTestKeyProvider("installation key"), u.a.clock, u.a.ids, Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	head := u.store.head.ReadableThrough
	_, err = moved.Restore(u.ctx, u.kg.ID, head)
	wantCode(t, "a restore of rows of the old key", err, CodeHashMismatch)
	if err := first.Verify(u.ctx, u.kg.ID); err != nil {
		t.Errorf("the rows are whole under the key that hashed them: %v", err)
	}
}
