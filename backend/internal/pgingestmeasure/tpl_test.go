package pgingestmeasure

import (
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"reflect"
	"strings"
	"testing"
)

// tplDump is what a test can see of the database of e.
func tplDump(t *testing.T, e *pgingestrig.PgiEnv) []string {
	t.Helper()
	var name string
	if err := e.Admin.QueryRowContext(e.Ctx, `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	base, _ := kernel.LookupEnv(pgconn.TestDSNEnv)
	lines, err := pgconn.DumpTestDatabase(e.Ctx, pgconn.WithDatabase(base, name))
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// [REQ-270]
func TestTplTheDatabaseATestOfTheReceivingStartsFromIsTheOneOpenCreateKGAndAttachSourceMakeTheSlowWay(t *testing.T) {
	for _, c := range [][2]string{{pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON}, {pgingestrig.RdfParitySource, pgingestrig.RdfParityMapping}} {
		plan := pgingestrig.PgiPlan(t, c[0], c[1])
		e := pgingestrig.PgiOpenOn(t, pgconn.NewTestDatabase(t))
		kg := e.Kg(t, 1)
		ref := e.Attach(t, kg, plan)
		s := pgingestrig.RdfNew(t, plan)
		if !reflect.DeepEqual(ref, s.Ref) || !reflect.DeepEqual(kg, s.Kg) {
			t.Fatalf("%s: the copy gives %+v %+v, the slow way %+v %+v", plan.Source.ID, s.Ref, s.Kg, ref, kg)
		}
		slow, copied := tplDump(t, e), tplDump(t, s.E)
		if strings.Join(slow, "\n") != strings.Join(copied, "\n") {
			t.Fatalf("%s: the copy differs from the database made the slow way (%d and %d lines)", plan.Source.ID, len(slow), len(copied))
		}
		if !strings.Contains(strings.Join(slow, "\n"), "row public."+pgschema.TableSourceDataset) {
			t.Errorf("%s: the dump does not show the datasets of the source", plan.Source.ID)
		}
		// what the test does next takes the numbers the slow way would: a second source gets the same numbers on both
		other := pgingestrig.PgiPlan(t, `{"id":"src_tpl","adapter":"file","datasets":[{"id":"ds_one","parser":"csv","natural_key":["k"],"columns":[{"name":"k"}]}]}`,
			`{"feeds":[{"id":"f_one","dataset":"ds_one","object_type":"Rack","creates_objects":true,"basis":"declared","attributes":[{"attribute":"name","column":"k"}],"identity":[{"components":[{"property":"asset_tag","column":"k"}]}]}]}`)
		if a, b := e.Attach(t, kg, other), s.E.Attach(t, s.Kg, other); !reflect.DeepEqual(a, b) {
			t.Errorf("%s: a second source is %+v on the copy and %+v the slow way", plan.Source.ID, b, a)
		}
	}
}
