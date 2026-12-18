package httpsource

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The rate that a source asked a read to reduce is told in the end of the dataset (ADR-0261), so that the run can say why it was slow. Every helper here begins
// with rrv.

// rrvReply is the answer of a source that limits: 429 or 503 with the time to wait.
func rrvReply(status int, wait string) hsReply {
	return hsReply{hsStatus: status, hsHeader: map[string][]string{"Retry-After": {wait}}, hsBody: "{}"}
}

// [REQ-1970]
// A read that was answered 429 and went on says in the end of its dataset how it was reduced and why: the status of the first answer, how many answers asked it,
// how long it waited because the source asked, and the rate of requests and the number at once before and after. The dataset is complete: the rate is no
// failure.
func TestRrvA429IsToldInTheEndOfTheDatasetWithWhyAndHowMuch(t *testing.T) {
	g := hsNew(t, hsDoc("", "", "", `,"max_concurrent_requests":3`), func(n int, r hsRequest) hsReply {
		if n <= 2 {
			return rrvReply(429, "2")
		}
		return hsJSON(`{"items":[{"serial":"a"}]}`)
	})
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil || len(pages) == 0 {
		t.Fatalf("the read: %v", err)
	}
	end := pages[len(pages)-1].End
	rr := end.RateReduced
	if !end.Complete || rr == nil {
		t.Fatalf("the end of the dataset: %+v", end)
	}
	want := ingest.RateReduced{Status: 429, Answers: 2, WaitedSeconds: 4, RequestsPerSecondFrom: 1000, RequestsPerSecondTo: 500, ConcurrentFrom: 3, ConcurrentTo: 1}
	if *rr != want {
		t.Errorf("the rate reduced is %+v, want %+v", *rr, want)
	}
}

// [REQ-1970]
// A source that is busy (503) reduces the rate as one that limits does; a read that was never answered 429 or 503 says nothing.
func TestRrvA503IsToldAndANormalReadSaysNothing(t *testing.T) {
	g := hsNew(t, hsDoc("", "", "", ""), func(n int, r hsRequest) hsReply {
		if n == 1 {
			return hsStatus(503)
		}
		return hsJSON(`{"items":[{"serial":"a"}]}`)
	})
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil || len(pages) == 0 {
		t.Fatalf("the read: %v", err)
	}
	if rr := pages[len(pages)-1].End.RateReduced; rr == nil || rr.Status != 503 || rr.Answers != 1 || rr.WaitedSeconds != 1 {
		t.Errorf("the rate reduced after a 503 is %+v", rr)
	}
	calm := hsNew(t, hsDoc("", "", "", ""), func(int, hsRequest) hsReply { return hsJSON(`{"items":[{"serial":"a"}]}`) })
	pages, err = calm.hsRead(ingest.PageOptions{})
	if err != nil || len(pages) == 0 {
		t.Fatalf("the calm read: %v", err)
	}
	if rr := pages[len(pages)-1].End.RateReduced; rr != nil {
		t.Errorf("a read that was not limited says %+v", rr)
	}
}
