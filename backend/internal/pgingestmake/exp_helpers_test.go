package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"sort"
	"strings"
	"testing"
	"time"
)

// expRetiringMapping is the mapping of the places, servers and virtual machines in which the feeds of the racks and of the servers
// retire the objects they make.
func expRetiringMapping(t *testing.T) string {
	t.Helper()
	m := strings.Replace(pgingestrig.PgiMappingJSON, `"object_type":"Rack","creates_objects":true,`, `"object_type":"Rack","creates_objects":true,"retires_objects":true,`, 1)
	m = strings.Replace(m, `"object_type":"PhysicalServer","creates_objects":true,`, `"object_type":"PhysicalServer","creates_objects":true,"retires_objects":true,`, 1)
	if strings.Count(m, "retires_objects") != 2 {
		t.Fatal("the mapping of the test was not made")
	}
	return m
}

func expPutFrom(s *pgingestrig.RdfSetup, t *testing.T, dataset, key string, link int64) {
	t.Helper()
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, state, target_no, retirable) VALUES ($1, $2, $3, %d, 0, 0, %d, $4, false)`,
		s.Ref.KGNo, pgschema.RefRoleLinkFrom, pgschema.RefResolved), s.Ref.SrcNo, s.RdfNo(dataset), key, link)
}

// expSnap is what the expansion made of the set of the run: the objects with the reason each is in it, by id, and the records that it
// made records of the run (the ones with the reason it gives), by dataset and key.
type expSnap struct {
	Objects map[string]int16
	Expands []string
}

func expSnapOf(s *pgingestrig.RdfSetup, t *testing.T) expSnap {
	t.Helper()
	out := expSnap{Objects: map[string]int16{}}
	k := s.Ref.KGNo
	rows, err := s.E.Admin.QueryContext(s.E.Ctx, fmt.Sprintf(`SELECT COALESCE(o.ref, n.ref), c.why FROM "s_%[1]d".calc_object c LEFT JOIN "s_%[1]d".object o ON o.obj_no = c.obj_no
		LEFT JOIN "s_%[1]d".calc_newobj n ON n.obj_no = c.obj_no`, k))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ref string
		var why int16
		if err := rows.Scan(&ref, &why); err != nil {
			t.Fatal(err)
		}
		out.Objects[ref] = why
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.RdfRecords(t) {
		if r.Why == pgschema.CalcWhyExpanded {
			out.Expands = append(out.Expands, r.Dataset+"/"+r.Key)
		}
	}
	sort.Strings(out.Expands)
	return out
}

func (a expSnap) expText() string {
	var objs []string
	for ref, why := range a.Objects {
		objs = append(objs, fmt.Sprintf("%s:%d", ref, why))
	}
	sort.Strings(objs)
	return fmt.Sprintf("objects %v, records %v", objs, a.Expands)
}

func (a expSnap) expSame(b expSnap) bool { return a.expText() == b.expText() }

// expReset puts the run back to the end of the identification: the objects and the records the expansion added are taken away and the
// place of the expansion is forgotten (a test does what the code that runs never does, to run the expansion again on the same run).
func expReset(s *pgingestrig.RdfSetup, t *testing.T, l ingest.RunLease) {
	t.Helper()
	k := s.Ref.KGNo
	s.E.Exec(t, fmt.Sprintf(`DELETE FROM "s_%d".calc_object WHERE why <> %d`, k, pgschema.ObjectWhyIdentified))
	s.E.Exec(t, fmt.Sprintf(`DELETE FROM "s_%d".%s`, k, pgschema.TableCalcXKey))
	s.E.Exec(t, fmt.Sprintf(`DELETE FROM "s_%d".calc_record WHERE why = %d`, k, pgschema.CalcWhyExpanded))
	s.E.Exec(t, `UPDATE sync_run SET calc_job = $2, calc_part = 0, counts = counts - 'expand' WHERE run_no = $1`, l.No, pgschema.CalcJobIdentify)
}

// expWorld is a KG that has had a run (the places, the servers and the virtual machines) and has a second run whose records are
// received, compared and identified, and the fixtures the rules of the expansion each have a case in.
type expWorld struct {
	s   *pgingestrig.RdfSetup
	l   ingest.RunLease
	old map[string]string
	// ids of the objects the cases are made of
	obj map[string]int64
}

const expServers1 = "asset_id,serial,manufacturer,rack_tag,power_state\nSV1,sn1,Zorvane,RK1,on\nSV2,sn2,Zorvane,RK2,off\nSV3,sn3,Zorvane,RK7,on\n"

const expServers2 = "asset_id,serial,manufacturer,rack_tag,power_state\nSV1,sn1x,Zorvane,RK1,on\nSV2,sn2,Zorvane,RK2,off\nSV3,sn3,Zorvane,RK7,on\n"

const expPlaces2 = "row_id,site,building,floor,room,rack,tag\n1,HQ,B1,F1,R1,rack a,RK1\n2,HQ,B1,F1,R1,rack b,RK7\n3,HQ,B1,F2,R2,rack z,RK9\n"

const expVMs2 = "{\"uuid\":\"u-1\",\"name\":\"vm uno\"}\n{\"uuid\":\"u-2\",\"name\":\"vm two\"}\n"

// expTexts are the datasets of the second run, with the rows of each in the order given (reversed, or as they are).
func expTexts(reverse bool) pgingestrig.PgiTexts {
	texts := pgingestrig.PgiTexts{"ds_places": expPlaces2, "ds_servers": expServers2, "ds_vms": expVMs2}
	if !reverse {
		return texts
	}
	for name, text := range texts {
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		head := []string{}
		if name != "ds_vms" {
			head, lines = lines[:1], lines[1:]
		}
		for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
			lines[i], lines[j] = lines[j], lines[i]
		}
		texts[name] = strings.Join(append(head, lines...), "\n") + "\n"
	}
	return texts
}

// expMakeWorld does the first run, puts the fixtures, and does the second run up to the end of the identification. The cases are:
//
//	retire_out: a link of the type that holds nothing, that starts at the server whose serial changes (so its object is left), made by X1
//	retire_in:  such a link that ends at the rack c, whose tag changes (a rack is identified by its tag here, so a new object is made), made by X2
//	key_old:    the server SV2 reads the tag the rack b had; key_new: the server SV3 reads the tag the rack b has now (the objects of the
//	            racks b and c are left, and the servers the links of whose ends are not touched are read again for the keys)
//	limit_out:  a link of the type that holds the start to one, starting at the object of the first virtual machine, made by X3
//	limit_in:   a link of the type that holds the end to one, ending at the object of the first virtual machine, made by X4
//	claim:      the record X5 claims the identifier the first virtual machine claims, for the object of the server SV2
func expMakeWorld(t *testing.T, mapping string, size int, reverse bool) *expWorld {
	t.Helper()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, mapping))
	l1, _ := pgingestrig.IdnPipeline(s, t, pgingestrig.PgiTexts{"ds_places": pgingestrig.PgiPlaces, "ds_servers": expServers1, "ds_vms": pgingestrig.PgiVMs}, pgingestrig.RdfT0, 0)
	pgingestrig.ExpApply(s, t)
	s.RdfSettle(t, l1)
	w := &expWorld{s: s, old: map[string]string{}, obj: map[string]int64{}}
	for _, r := range []struct{ ds, key string }{{"ds_servers", "SV1"}, {"ds_servers", "SV2"}, {"ds_places", "2"}, {"ds_places", "3"}, {"ds_vms", "u-1"}} {
		w.old[r.key] = pgingestrig.ExpRefOf(s, t, r.ds, r.key)
		w.obj[r.key] = pgingestrig.ExpObjOf(s, t, r.ds, r.key)
	}
	for _, x := range []string{"X1", "X2", "X3", "X4", "X5"} {
		s.RdfPutRaw(t, pgingestrig.RdfRaw{Dataset: "ds_servers", Key: x, Content: x})
	}
	// the records are kept under the declaration the dataset has, as the records of a run are (the computation of everything reads only those)
	s.E.Exec(t, fmt.Sprintf(`UPDATE %s r SET decl_rev = d.decl_rev FROM source_dataset d WHERE d.dataset_no = r.dataset_no AND r.key IN ('X1', 'X2', 'X3', 'X4', 'X5')`, pgingestrig.PgiTable(s.Ref, pgschema.TableRawRecord)))
	pgingestrig.ExpPutLink(s, t, 9003, pgingestrig.ExpTypeFree, w.obj["SV1"], w.obj["SV2"])
	expPutFrom(s, t, "ds_servers", "X1", 9003)
	pgingestrig.ExpPutLink(s, t, 9005, pgingestrig.ExpTypeFree, w.obj["SV2"], w.obj["3"])
	expPutFrom(s, t, "ds_servers", "X2", 9005)
	pgingestrig.ExpPutLink(s, t, 9006, pgingestrig.ExpTypeFromOne, w.obj["u-1"], w.obj["SV2"])
	expPutFrom(s, t, "ds_servers", "X3", 9006)
	pgingestrig.ExpPutLink(s, t, 9008, pgingestrig.ExpTypeToOne, w.obj["SV2"], w.obj["u-1"])
	expPutFrom(s, t, "ds_servers", "X4", 9008)
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%[1]d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state, retirable)
		SELECT src_no, dataset_no, 'X5', role, def_no, sub, lookup_hash, $2, state, false FROM "s_%[1]d".record_ref WHERE dataset_no = $1 AND key = 'u-1' AND role = %[2]d`, s.Ref.KGNo, pgschema.RefRoleClaim),
		s.RdfNo("ds_vms"), w.obj["SV2"])
	w.l, _ = pgingestrig.IdnPipeline(s, t, expTexts(reverse), pgingestrig.RdfT0.Add(time.Hour), size)
	return w
}

// expRun does the expansion of the second run from its start, leaving the rules named out.
func (w *expWorld) expRun(t *testing.T, size int, full bool, skip ...string) (ingest.ExpandCounts, expSnap) {
	t.Helper()
	expReset(w.s, t, w.l)
	w.s.E.St.ExpTest = &pgingest.ExpHook{Skip: func(rule string) bool {
		for _, r := range skip {
			if r == rule {
				return true
			}
		}
		return false
	}}
	counts, err := ingest.RunExpand(w.s.E.Ctx, w.s.E.St, w.l, ingest.ExpandStart{Full: full, Rows: size, Cards: pgingestrig.ExpCards(), Feeds: pgingestrig.ExpFeeds(w.s)})
	if err != nil {
		t.Fatal(err)
	}
	return counts, expSnapOf(w.s, t)
}
