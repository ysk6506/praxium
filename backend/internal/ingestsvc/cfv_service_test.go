package ingestsvc_test

import (
	"errors"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What the service gives of the safeguards of a run and of the record problems of a source of a KG (ADR-0154). Every helper here starts with
// cfv; they declare no method.

// [REQ-994] [REQ-776]
func TestCfvTheServiceGivesTheReasonsOfARunItLetGoOnAndTheRecordProblemsOfASourceOfAKG(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	e.svcDefineSmall("src_two")
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Guards = func(accept []string) ingest.Guard {
			policy, err := ingest.ServicePolicy(accept)
			if err != nil {
				t.Error(err)
			}
			return &ingest.Safeguard{Policy: policy, Live: e.store}
		}
	})
	no, err := s.Start(e.ctx, "svc", "src_inv", []string{ingest.GuardFirstApply})
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	run, err := s.Get(e.ctx, no)
	if err != nil || len(run.Guard) != 1 || run.Guard[0] != (ingestsvc.GuardReason{Code: ingest.GuardFirstApply}) {
		t.Fatalf("the reasons of the run: %+v %v", run.Guard, err)
	}
	// the problems of the source as the store has them, by the name of the KG and by its id
	_, want, err := e.store.SourceProblems(e.ctx, e.kg.ID, "src_inv", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, kg := range []string{"svc", e.kg.ID.String()} {
		page, err := s.RecordProblems(e.ctx, kg, "src_inv", ingestsvc.ProblemQuery{Limit: ingestsvc.MaxProblemPage, Count: true})
		if err != nil || !page.Attached || page.Total != want || len(page.Problems) != want {
			t.Errorf("the problems of the source in %s: %+v %v (the store counts %d)", kg, page, err, want)
		}
	}
	// a source of the definitions that is not put to the KG has none; one of neither is not found, as a KG that is not there
	if page, err := s.RecordProblems(e.ctx, "svc", "src_two", ingestsvc.ProblemQuery{Limit: 5, Count: true}); err != nil || page.Attached || page.Total != 0 ||
		len(page.Problems) != 0 {
		t.Errorf("a source not put to the KG: %+v %v", page, err)
	}
	for name, c := range map[string]struct {
		kg, source string
		q          ingestsvc.ProblemQuery
		code       kernel.Code
	}{
		"no source":       {"svc", "src_none", ingestsvc.ProblemQuery{Limit: 5}, kernel.CodeNotFound},
		"no KG":           {"kg-other", "src_inv", ingestsvc.ProblemQuery{Limit: 5}, graph.CodeKGNotFound},
		"a limit too big": {"svc", "src_inv", ingestsvc.ProblemQuery{Limit: ingestsvc.MaxProblemPage + 1}, kernel.CodeInvalidValue},
		"no kind":         {"svc", "src_inv", ingestsvc.ProblemQuery{Limit: 5, Kinds: []string{"nothing"}}, kernel.CodeInvalidValue},
	} {
		if _, err := s.RecordProblems(e.ctx, c.kg, c.source, c.q); !svcCodeIs(err, c.code) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the definitions that cannot be read are the service's error for a source the KG does not have
	e.src.mu.Lock()
	e.src.beginErr = errors.New("the definitions cannot be read")
	e.src.mu.Unlock()
	if _, err := s.RecordProblems(e.ctx, "svc", "src_two", ingestsvc.ProblemQuery{Limit: 5}); err == nil {
		t.Error("the definitions that cannot be read were not told")
	}
	if kinds := ingestsvc.ProblemKinds(); len(kinds) == 0 || ingestsvc.KeyText("a\x1fb") != "a|b" {
		t.Errorf("the kinds %v and the text of a key", kinds)
	}
}

// [REQ-108]
// The service tells when a source was last read in full: the start of its newest full run that succeeded, and nothing for a source that
// has none.
func TestSvcObservedThroughIsTheStartOfTheLastFullRun(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	s, _ := e.svcService("srv-a", nil)
	if got, err := s.ObservedThrough(e.ctx, e.kg.ID); err != nil || len(got) != 0 {
		t.Fatalf("before any run: %v %v", got, err)
	}
	no, err := s.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	run, err := s.Get(e.ctx, no)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ObservedThrough(e.ctx, e.kg.ID)
	if err != nil || len(got) != 1 || !got["src_inv"].Equal(run.StartedAt) || run.StartedAt.IsZero() {
		t.Fatalf("observed through %v (%v), the run started %v", got, err, run.StartedAt)
	}
}
