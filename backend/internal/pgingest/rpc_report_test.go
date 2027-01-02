package pgingest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The count of the records an identification leaves unresolved (ADR-0264): the report of a run says, as identify.unresolved, how many records of its own source are left without an
// object when it ends, and that is the number of problems of its own that say so (context_parent_missing). The records of other sources that the run read again to find them a parent
// are not in it: the report counts their problems apart (other_sources). Every helper starts with rpc. The data is made up.

// rpcWorld is a KG with two sources of the same shape (the schedulers, the projects and the limits of mck_test.go): the first has a limit whose project nobody makes, and the second
// says limits of its own, one of them with the key of a limit of the first.
func rpcWorld(t *testing.T) prkKG {
	t.Helper()
	one := strings.ReplaceAll(mckSource, "src_mck", "src_rpc1")
	two := strings.ReplaceAll(mckSource, "src_mck", "src_rpc2")
	return prkNew(t, pgiPlan(t, one, mckMapping), pgiPlan(t, two, mckMapping), false)
}

var rpcFirst = mckTexts([]string{"S1,slurm,c1", "S2,slurm,c2"}, []string{"P1", "P2"}, []string{"L1,slurm,c1,P1,quota", "L2,slurm,c1,P2,quota", "L5,slurm,c1,P9,quota"})

// rpcSecond is the second source: a scheduler and a project of its own, which limits of its own have for their parents the moment they are made (M2: both, M3: the project, M4: the
// scheduler), and a limit with the key of the limit L1 of the first source (M1). lost adds a limit whose project nobody makes.
func rpcSecond(lost bool) pgiTexts {
	limits := []string{"M1,slurm,c1,P1,quota", "M2,slurm,c3,P3,quota", "M3,slurm,c1,P3,quota", "M4,slurm,c3,P1,quota"}
	if lost {
		limits = append(limits, "M6,slurm,c3,P8,quota")
	}
	return mckTexts([]string{"S3,slurm,c3"}, []string{"P3"}, limits)
}

// rpcRun runs the second source, as a run that is applied at once or as one that waits for its review and is confirmed, and gives its report.
func rpcRun(t *testing.T, k prkKG, texts pgiTexts, confirm bool) ingest.RunReport {
	t.Helper()
	v := k.vb
	if !confirm {
		return prkRun(t, v, texts, 1).Report
	}
	v.clock.Set(rdfT0.Add(13 * time.Hour))
	l, err := v.s.e.st.OpenRun(v.s.e.ctx, ingest.RunOpen{KG: v.s.kg.ID, Source: v.s.plan.Source.ID, Owner: v.owner, Term: time.Minute, DefinitionSet: v.plans.DefinitionSet(),
		ApplyMode: ingest.ApplyAfterConfirmation})
	if err != nil {
		t.Fatal(err)
	}
	res, err := flwFlowOf(v, texts).Run(v.s.e.ctx, l, nil)
	if err != nil || res.Left != ingest.LeftAwaiting {
		t.Fatalf("the run that waits for its review came out as %+v: %v", res, err)
	}
	l2, err := v.s.e.st.ConfirmReview(v.s.e.ctx, l.No, v.owner, time.Minute, v.plans.DefinitionSet(), ingest.RunSet{})
	if err != nil {
		t.Fatal(err)
	}
	res, err = flwFlowOf(v, texts).Run(v.s.e.ctx, l2, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the confirmed run came out as %+v: %v", res, err)
	}
	return res.Report
}

// rpcCount is what a report says of its own source's problems of one code.
func rpcCount(counts []ingest.ReportCount, code string) int {
	for _, c := range counts {
		if c.Code == code {
			return c.Count
		}
	}
	return 0
}

// rpcOwnUnresolved is how many records of the source of the server the KG holds, at the moment, with no object.
func rpcOwnUnresolved(k prkKG, v *flwServer, t *testing.T) int {
	t.Helper()
	return v.s.e.count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".record_ref WHERE role = %d AND state = %d AND src_no = %d`, v.s.ref.KGNo, pgschema.RefRoleIdentity, pgschema.RefUnresolved, v.s.ref.SrcNo))
}

// A report counts the records its own source left unresolved: no more (the records of another source that the run read again are not its own), and no fewer; the count is the one of the
// problems that say so and of the references the KG holds, whether the run was applied at once or waited for its review, and whatever the parents the run made in the same run did.
//
// [REQ-1990] [REQ-1991]
func TestRpcTheUnresolvedOfAReportAreTheRecordsOfItsOwnSourceThatHaveNoObjectWhenItEnds(t *testing.T) {
	for _, c := range []struct {
		name    string
		lost    bool
		confirm bool
		want    int
	}{
		{"nothing is missing, applied at once", false, false, 0},
		{"nothing is missing, confirmed", false, true, 0},
		{"a project nobody makes, applied at once", true, false, 1},
		{"a project nobody makes, confirmed", true, true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			k := rpcWorld(t)
			first := prkRun(t, k.va, rpcFirst, 0).Report
			if n := first.Identify.Unresolved; n != 1 || rpcCount(first.Problems, "context_parent_missing") != 1 || rpcOwnUnresolved(k, k.va, t) != 1 {
				t.Fatalf("the first source: the report says %d unresolved, the problems %v, the references %d; want one of each", n, first.Problems, rpcOwnUnresolved(k, k.va, t))
			}
			r := rpcRun(t, k, rpcSecond(c.lost), c.confirm)
			// the parents the run makes in the same run are found by the rounds after the first: the identification went through more than one
			if rounds := k.b.e.count(t, `SELECT (counts #>> '{identify,rounds}')::int FROM sync_run WHERE src_no = $1 ORDER BY run_no DESC LIMIT 1`, k.b.ref.SrcNo); rounds < 2 {
				t.Errorf("the identification of the second source went through %d rounds, wanted several for the parents that the run makes", rounds)
			}
			problems := rpcCount(r.Problems, "context_parent_missing")
			if r.Identify.Unresolved != c.want || problems != c.want || rpcOwnUnresolved(k, k.vb, t) != c.want {
				t.Errorf("the second source: the report says %d unresolved, its problems say %d, the KG holds %d records of it with no object; want %d of each\nthe report: %+v %v %v",
					r.Identify.Unresolved, problems, rpcOwnUnresolved(k, k.vb, t), c.want, r.Identify, r.Problems, r.OtherSources)
			}
			// the record of the first source that is left still has no object, and is told as the problem of another source
			if n := rpcCount(r.OtherSources, "context_parent_missing"); n != 1 || rpcOwnUnresolved(k, k.va, t) != 1 {
				t.Errorf("the record of the first source: the report counts %d problems of other sources, the KG holds %d records of it with no object; want 1 of each", n, rpcOwnUnresolved(k, k.va, t))
			}
		})
	}
}
