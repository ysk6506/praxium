package pgingestrig

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strings"
)

// prkPlans are the plans of the two sources with the ranks given (a rank below 0 leaves the field out): the first one names a server by its
// asset id (SV...), the second one by its mount (M...), and both make the servers, so that one serial is one server whatever the source.
func PrkPlans(t TB, rankA, rankB int) (*ingest.Plan, *ingest.Plan) {
	t.Helper()
	ranked := func(src string, rank int) string {
		if rank < 0 {
			return src
		}
		return strings.Replace(src, `"adapter":"file"`, fmt.Sprintf(`"rank":%d,"adapter":"file"`, rank), 1)
	}
	return PgiPlan(t, ranked(RclSourceA, rankA), RclMappingA), PgiPlan(t, ranked(RclSourceB, rankB), RclMappingBOwn)
}

// prkKG is a KG with the two sources put to it, and a server of each source's runs with the plans of both.
type PrkKG struct {
	A, B   *RdfSetup
	Va, Vb *FlwServer
}

// prkNew makes the KG with the plans given, the source of the first plan put to it first unless bFirst.
func PrkNew(t TB, planA, planB *ingest.Plan, bFirst bool) PrkKG {
	t.Helper()
	var a, b *RdfSetup
	if bFirst {
		b = RdfNew(t, planB)
		a = &RdfSetup{E: b.E, Kg: b.Kg, Plan: planA, Ref: b.E.Attach(t, b.Kg, planA)}
	} else {
		a = RdfNew(t, planA)
		b = &RdfSetup{E: a.E, Kg: a.Kg, Plan: planB, Ref: a.E.Attach(t, a.Kg, planB)}
	}
	k := PrkKG{A: a, B: b}
	PrkServe(&k, t, planA, planB)
	return k
}

// prkServe gives the servers of the two sources the plans given (a nil plan is a source the definitions do not have).
func PrkServe(k *PrkKG, t TB, planA, planB *ingest.Plan) {
	t.Helper()
	plans := map[int64]*ingest.Plan{}
	if planA != nil {
		plans[k.A.Ref.SrcNo] = planA
	}
	if planB != nil {
		plans[k.B.Ref.SrcNo] = planB
	}
	k.Va, k.Vb = FlwServerOf(k.A, t, "server-a", plans), FlwServerOf(k.B, t, "server-b", plans)
}

var PrkTextsA = RclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"})

var PrkTextsB = RclTextsB([]string{"RA,RK1"}, []string{"M7,Zorvane,sn7,RK1,5", "M9,Zorvane,sn9,RK1,6"})

// prkGo runs the texts of a source by its server at the n-th time with the guard given (none when nil), and says how it ended.
func PrkGo(v *FlwServer, t TB, texts PgiTexts, n int, guard ingest.Guard) (ingest.RunLease, ingest.FlowResult) {
	t.Helper()
	return GrdGo(v, t, texts, GrdAt(n), guard)
}

// prkOK fails the test when a run did not succeed.
func PrkOK(t TB, what string, res ingest.FlowResult) {
	t.Helper()
	if res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("%s came out as %+v", what, res.End)
	}
}

// prkRun runs the texts by the server with no guard.
func PrkRun(t TB, v *FlwServer, texts PgiTexts, n int) ingest.FlowResult {
	t.Helper()
	_, res := PrkGo(v, t, texts, n, nil)
	return res
}

// prkService is the safeguards of the service, accepting the reasons given.
func PrkService(s *RdfSetup, t TB, accept ...string) *ingest.Safeguard {
	t.Helper()
	return GrdSafeguard(s, t, ingest.ServicePolicy, accept...)
}

// prkRulesOf is the number of the rules of the computation the source of the setup applied last by.
func PrkRulesOf(s *RdfSetup, t TB) int {
	t.Helper()
	return s.E.Count(t, `SELECT `+pgschema.ColAppliedRules+` FROM source_state WHERE src_no = $1`, s.Ref.SrcNo)
}
