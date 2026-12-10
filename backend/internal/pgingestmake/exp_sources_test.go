package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strings"
	"testing"
	"time"
)

// [REQ-891] [REQ-898]
func TestExpAnObjectThatARecordOfAnotherSourceStandsUnderIsNotACandidateAndOneThatNoRecordStandsUnderIs(t *testing.T) {
	mapping := strings.Replace(pgingestrig.IdnServerMapping, `"creates_objects":true,`, `"creates_objects":true,"retires_objects":true,`, 1)
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, mapping))
	l1, _ := pgingestrig.IdnPipeline(s, t, pgingestrig.IdnServers("A,sn1,Zorvane,u1"), pgingestrig.RdfT0, 0)
	pgingestrig.ExpApply(s, t)
	s.RdfSettle(t, l1)
	obj := pgingestrig.ExpObjOf(s, t, "ds_s", "A")
	// a record of a second source stands under the object too
	other := s.E.Attach(t, s.Kg, pgingestrig.PgiPlan(t, idnOtherSource, idnOtherMapping))
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate) VALUES ($1, $2, 'B1', $3, $4, 0, 1, 0)`, pgingestrig.PgiTable(other, pgschema.TableRawRecord)),
		other.SrcNo, other.Datasets["ds_b"], pgingestrig.RdfHash("B1"), pgingest.TextArray([]string{"B1", "sn1", "Zorvane"}))
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, target_no, state, retirable) VALUES ($1, $2, 'B1', %d, 0, 0, $3, %d, true)`,
		s.Ref.KGNo, pgschema.RefRoleIdentity, pgschema.RefResolved), other.SrcNo, other.Datasets["ds_b"], obj)
	// the record of the first source says another serial: it leaves the object
	l, _ := pgingestrig.IdnPipeline(s, t, pgingestrig.IdnServers("A,sn1x,Zorvane,u1x"), pgingestrig.RdfT0.Add(time.Hour), 0)
	start := ingest.ExpandStart{Feeds: pgingestrig.ExpFeeds(s)}
	if _, err := ingest.RunExpand(s.E.Ctx, s.E.St, l, start); err != nil {
		t.Fatal(err)
	}
	if why := s.E.Count(t, fmt.Sprintf(`SELECT why FROM "s_%d".calc_object WHERE obj_no = $1`, s.Ref.KGNo), obj); int16(why) != pgschema.ObjectWhyOldRef {
		t.Errorf("an object a record of another source stands under is %d", why)
	}
	// the record of the other source goes: nothing stands under it, and a reference of the first source says it may be retired
	s.E.Exec(t, fmt.Sprintf(`DELETE FROM "s_%d".record_ref WHERE src_no = $1`, s.Ref.KGNo), other.SrcNo)
	expReset(s, t, l)
	if _, err := ingest.RunExpand(s.E.Ctx, s.E.St, l, start); err != nil {
		t.Fatal(err)
	}
	if why := s.E.Count(t, fmt.Sprintf(`SELECT why FROM "s_%d".calc_object WHERE obj_no = $1`, s.Ref.KGNo), obj); int16(why) != pgschema.ObjectWhyRetire {
		t.Errorf("an object no record stands under is %d", why)
	}
	// and when the reference that is kept is not retirable (no feed that retires made it), it is not
	s.E.Exec(t, fmt.Sprintf(`UPDATE "s_%d".record_ref SET retirable = false`, s.Ref.KGNo))
	expReset(s, t, l)
	if _, err := ingest.RunExpand(s.E.Ctx, s.E.St, l, start); err != nil {
		t.Fatal(err)
	}
	if why := s.E.Count(t, fmt.Sprintf(`SELECT why FROM "s_%d".calc_object WHERE obj_no = $1`, s.Ref.KGNo), obj); int16(why) != pgschema.ObjectWhyOldRef {
		t.Errorf("an object that no retiring feed made, that no record stands under, is %d", why)
	}
}
