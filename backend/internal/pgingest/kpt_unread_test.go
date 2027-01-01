package pgingest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// A record that cannot be read again (the declaration of its dataset changed, or the definitions no longer have its source) takes part in the computation of the
// objects with the keys that were kept of it (ADR-0266 decision 8). The data is made up. Every helper and type starts with kpt.

const kptSource = `{"id":"src_kpt%[1]s","name":"kpt%[1]s","adapter":"file","datasets":[
 {"id":"ds_kpt%[1]s","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"uuid"}]}]}`

const kptMapping = `{"feeds":[
 {"id":"f_kpt%[1]s","dataset":"ds_kpt%[1]s","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1},
              {"components":[{"property":"system_uuid","column":"uuid"}],"priority":2}]}]}`

// kptKG is a KG with two sources that make servers, a and b, whose rows are "asset_id,serial,uuid".
type kptKG struct {
	k    prkKG
	a, b *ingest.Plan
	n    int
}

func kptNew(t *testing.T) *kptKG {
	t.Helper()
	plan := func(s string) *ingest.Plan { return pgiPlan(t, fmt.Sprintf(kptSource, s), fmt.Sprintf(kptMapping, s)) }
	a, b := plan("a"), plan("b")
	return &kptKG{k: prkNew(t, a, b, false), a: a, b: b}
}

func kptTexts(source string, rows []string) pgiTexts {
	lines := make([]string, len(rows))
	for i, r := range rows {
		cells := strings.Split(r, ",")
		lines[i] = strings.Join([]string{cells[0], cells[1], "Zorvane", cells[2]}, ",")
	}
	return pgiTexts{"ds_kpt" + source: "asset_id,serial,manufacturer,uuid\n" + idnJoin(lines...)}
}

func (k *kptKG) run(t *testing.T, source string, rows ...string) {
	t.Helper()
	v := k.k.va
	if source == "b" {
		v = k.k.vb
	}
	_, res := prkGo(v, t, kptTexts(source, rows), k.n, nil)
	k.n++
	prkOK(t, fmt.Sprintf("run %d of the source %s", k.n, source), res)
}

// unreadable makes the records of the source a ones that cannot be read again, in one of the two ways.
func (k *kptKG) unreadable(t *testing.T, how string) {
	t.Helper()
	if how == "no plan" {
		prkServe(&k.k, t, nil, k.b)
		return
	}
	k.k.a.e.exec(t, "UPDATE source_dataset SET decl_rev = decl_rev + 1 WHERE dataset_no = $1", k.k.a.ref.Datasets["ds_kpta"])
}

// objects is the records (by their natural key) that stand on each open object, the objects in the order of their first record: "SV1 M1 | SV2".
func (k *kptKG) objects(t *testing.T) string {
	t.Helper()
	return k.k.a.e.text(t, fmt.Sprintf(`SELECT coalesce(string_agg(g, ' | ' ORDER BY g COLLATE "C"), '') FROM (SELECT string_agg(f.key, ' ' ORDER BY f.key COLLATE "C") AS g
		FROM "s_%[1]d".record_ref f JOIN "s_%[1]d".object o ON o.obj_no = f.target_no WHERE f.role = %[2]d AND f.state = %[3]d AND o.retired_seq IS NULL GROUP BY o.obj_no) x`,
		k.k.a.ref.KGNo, pgschema.RefRoleIdentity, pgschema.RefResolved))
}

// conflicts is the records that are said to claim a key that is nobody's, each line once.
func (k *kptKG) conflicts(t *testing.T) string {
	t.Helper()
	return k.k.a.e.text(t, fmt.Sprintf(`SELECT coalesce(string_agg(key, ' ' ORDER BY key COLLATE "C"), '') FROM "s_%d".%s WHERE kind = '%s'`,
		k.k.a.ref.KGNo, pgschema.TableRecordProblem, pgschema.ProblemIdentityConflict))
}

var kptWays = []string{"declaration", "no plan"}

// [REQ-2052]
func TestKptARecordThatCannotBeReadIsOneObjectWithTheRecordsThatShareAStrongKeyWithIt(t *testing.T) {
	for _, how := range kptWays {
		t.Run(how, func(t *testing.T) {
			k := kptNew(t)
			// the object of the uuid is there first, so that it is the one the three are
			k.run(t, "b", "M1,,u9")
			k.run(t, "a", "SV1,sn1,")
			k.unreadable(t, how)
			k.run(t, "b", "M1,,u9", "M2,sn1,u9")
			if got := k.objects(t); got != "M1 M2 SV1" {
				t.Errorf("the objects are %q", got)
			}
		})
	}
}

// [REQ-2052] [REQ-882]
func TestKptARecordThatCannotBeReadKeepsApartTheRecordThatHasAnotherValueOfAStrongKey(t *testing.T) {
	for _, how := range kptWays {
		t.Run(how, func(t *testing.T) {
			k := kptNew(t)
			k.run(t, "a", "SV1,sn1,u1")
			k.unreadable(t, how)
			k.run(t, "b", "M1,sn2,u1")
			if got := k.objects(t); got != "M1 | SV1" {
				t.Errorf("the objects are %q", got)
			}
			if got := k.conflicts(t); got != "M1 SV1" {
				t.Errorf("the records of the key that is nobody's are %q", got)
			}
			// computed again, the lines are not told twice
			k.run(t, "b", "M1,sn2,u1", "M3,sn3,u1")
			if got := k.objects(t); got != "M1 | M3 | SV1" {
				t.Errorf("the objects after another record are %q", got)
			}
			if got := k.conflicts(t); got != "M1 M3 SV1" {
				t.Errorf("the records of the key that is nobody's are %q", got)
			}
		})
	}
}

// [REQ-2052]
func TestKptTwoRecordsThatCannotBeReadAndHaveOtherValuesOfAStrongKeyStayTwo(t *testing.T) {
	for _, how := range kptWays {
		t.Run(how, func(t *testing.T) {
			k := kptNew(t)
			k.run(t, "a", "SV1,sn1,u1", "SV2,sn2,u2")
			k.unreadable(t, how)
			// one record gives the serial of the first and the uuid of the second
			k.run(t, "b", "M1,sn1,u2")
			if got := k.objects(t); got != "M1 SV1 | SV2" {
				t.Errorf("the objects are %q", got)
			}
		})
	}
}

// readable makes the records of the source a ones that can be read again: the source is back in the definitions, or it sends its rows again under the
// declaration its dataset has now.
func (k *kptKG) readable(t *testing.T, how string, rows ...string) {
	t.Helper()
	if how == "no plan" {
		prkServe(&k.k, t, k.a, k.b)
	}
	k.run(t, "a", rows...)
}

// [REQ-2052]
func TestKptObjectsThatBecomeOneTakeAlongTheRecordsThatCannotBeRead(t *testing.T) {
	for _, how := range kptWays {
		t.Run(how, func(t *testing.T) {
			k := kptNew(t)
			k.run(t, "a", "SV1,sn1,", "SV2,,u2")
			k.unreadable(t, how)
			// one record gives the key of each of the two
			k.run(t, "b", "M1,sn1,u2")
			if got := k.objects(t); got != "M1 SV1 SV2" {
				t.Errorf("the objects are %q", got)
			}
			if got := k.alive(t); got != "1" {
				t.Errorf("%s objects are open", got)
			}
			// computed again with nothing new, and then with the records read again, they stay one
			k.run(t, "b", "M1,sn1,u2")
			k.readable(t, how, "SV1,sn1,", "SV2,,u2")
			if got := k.objects(t); got != "M1 SV1 SV2" {
				t.Errorf("the objects with the records read again are %q", got)
			}
			if got := k.alive(t); got != "1" {
				t.Errorf("with the records read again %s objects are open", got)
			}
		})
	}
}

// alive is how many objects are open.
func (k *kptKG) alive(t *testing.T) string {
	t.Helper()
	return k.k.a.e.text(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".object WHERE retired_seq IS NULL`, k.k.a.ref.KGNo))
}
