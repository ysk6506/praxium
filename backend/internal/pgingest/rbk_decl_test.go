package pgingest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// A run whose dataset declares other columns than the records it kept were received by does not fail, and the revision of the declaration moves with
// the declaration (ADR-0237). Every helper here starts with rbk, so that none meets a name of another test file of this folder; they declare no method.

const rbkTwoColumns = `{"id":"src_rbk","adapter":"file","datasets":[
 {"id":"ds_rk","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]}]}`

const rbkThreeColumns = `{"id":"src_rbk","adapter":"file","datasets":[
 {"id":"ds_rk","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"},{"name":"hall"}]}]}`

// rbkLabeled is the source with only a name added: what it declares for the cells is the same.
const rbkLabeled = `{"id":"src_rbk","name":"a label","adapter":"file","datasets":[
 {"id":"ds_rk","name":"another label","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]}]}`

var (
	rbkMapping = pssRacksMapping
	rbkBoth    = pgiTexts{"ds_rk": "rack_id,tag\n" + idnJoin("RA,RK1", "RB,RK2")}
	rbkOnlyA3  = pgiTexts{"ds_rk": "rack_id,tag,hall\n" + idnJoin("RA,RK1,H1")}
	rbkOnlyA2  = pgiTexts{"ds_rk": "rack_id,tag\n" + idnJoin("RA,RK1")}
)

// rbkRun runs the texts of the source with the plan given, the n-th time.
func rbkRun(a *rdfSetup, t *testing.T, plan *ingest.Plan, texts pgiTexts, n int) {
	t.Helper()
	v := flwServerOf(a, t, "server-a", map[int64]*ingest.Plan{a.ref.SrcNo: plan})
	pssRun(v, t, texts, n)
}

// rbkDecl is the revision of the declaration of the dataset and whether it kept a fingerprint.
func rbkDecl(a *rdfSetup, t *testing.T) string {
	t.Helper()
	return a.e.text(t, `SELECT decl_rev || '/' || (decl_hash IS NOT NULL) FROM source_dataset WHERE dataset_id = 'ds_rk'`)
}

// rbkCurrent is how many raw records of the dataset are kept under the revision the dataset has.
func rbkCurrent(a *rdfSetup, t *testing.T) string {
	t.Helper()
	return a.e.text(t, fmt.Sprintf(`SELECT count(*) FILTER (WHERE r.decl_rev = d.decl_rev) || '/' || count(*) FROM "s_%d".raw_record r JOIN source_dataset d ON d.dataset_no = r.dataset_no WHERE r.src_no = %d`,
		a.ref.KGNo, a.ref.SrcNo))
}

// [REQ-1402] [REQ-1403]
func TestRbkAColumnAddedOrTakenBackMovesTheRevisionOfTheDeclarationAndAKeptRecordOfTheOtherShapeDoesNotFailTheRun(t *testing.T) {
	two, three := pgiPlan(t, rbkTwoColumns, rbkMapping), pgiPlan(t, rbkThreeColumns, rbkMapping)
	a := rdfNew(t, two)
	rbkRun(a, t, two, rbkBoth, 0)
	if got := rbkDecl(a, t); got != "0/true" {
		t.Fatalf("after the first run the dataset is at %s", got)
	}
	// a label is not a declaration of the cells
	rbkRun(a, t, pgiPlan(t, rbkLabeled, rbkMapping), rbkBoth, 1)
	if got := rbkDecl(a, t); got != "0/true" {
		t.Errorf("a label raised the revision: %s", got)
	}
	// a column is added and the record of RB is not shown again: it is kept with the two cells it had
	rbkRun(a, t, three, rbkOnlyA3, 2)
	if got := rbkDecl(a, t); got != "1/true" {
		t.Errorf("after the column was added the dataset is at %s", got)
	}
	if got := rbkCurrent(a, t); got != "1/2" {
		t.Errorf("the records of the declaration of now are %s (the one shown, of two)", got)
	}
	// the column is taken back, and RB, still not shown, has its two cells under the revision before
	rbkRun(a, t, two, rbkOnlyA2, 3)
	if got := rbkDecl(a, t); got != "2/true" {
		t.Errorf("after the column was taken back the dataset is at %s", got)
	}
	// the same declaration again moves nothing
	rbkRun(a, t, two, rbkOnlyA2, 4)
	if got := rbkDecl(a, t); got != "2/true" {
		t.Errorf("the same declaration moved the revision: %s", got)
	}
}

// [REQ-1404]
func TestRbkADatasetThatKeptNoFingerprintGetsOneAndItsRevisionMovesOnlyWhenARecordHasOtherCellsThanItsColumns(t *testing.T) {
	two, three := pgiPlan(t, rbkTwoColumns, rbkMapping), pgiPlan(t, rbkThreeColumns, rbkMapping)
	a := rdfNew(t, two)
	rbkRun(a, t, two, rbkBoth, 0)
	// a dataset received by a program before the fingerprint was kept: its records fit its columns, so the revision stays and the fingerprint is written
	a.e.exec(t, `UPDATE source_dataset SET decl_hash = NULL`)
	rbkRun(a, t, two, rbkBoth, 1)
	if got := rbkDecl(a, t); got != "0/true" {
		t.Errorf("a dataset with no fingerprint whose records fit: %s", got)
	}
	// the one an earlier run was left with: the columns changed, the revision did not, and a record kept has the cells of the columns before
	a.e.exec(t, `UPDATE source_dataset SET decl_hash = NULL`)
	rbkRun(a, t, three, rbkOnlyA3, 2)
	if got := rbkDecl(a, t); got != "1/true" {
		t.Errorf("a dataset with no fingerprint and a record of other cells: %s", got)
	}
	if got := strings.Count(rbkCurrent(a, t), "/"); got != 1 {
		t.Errorf("%s", rbkCurrent(a, t))
	}
}
