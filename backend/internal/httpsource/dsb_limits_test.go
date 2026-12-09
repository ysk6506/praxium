package httpsource

import (
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-488] The bytes of all the responses of a dataset, after they are unpacked, are bounded by max_dataset_bytes: the read that has taken in
// that much asks for nothing more and the dataset is not complete, with the reason naming the limit.
func TestTheBytesOfAllTheResponsesOfADatasetAreBoundedByMaxDatasetBytes(t *testing.T) {
	g := hsNew(t, hsDoc("", "", hsPageKind(4, 1, true), ""), hsAPI(ingest.PagePage, 10, 4, 1))
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil || !hsLast(t, pages).End.Complete {
		t.Fatalf("with the default limit the dataset is read whole: %v", err)
	}
	g = hsNew(t, hsDoc("", "", hsPageKind(4, 1, true), ""), hsAPI(ingest.PagePage, 10, 4, 1))
	g.hsReader.set.maxDataset = 1
	pages, err = g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	end := hsLast(t, pages).End
	if end.Complete || !strings.Contains(end.Reason, "max_dataset_bytes") || len(g.hsSrv.hsSeen) != 1 {
		t.Fatalf("a read that has the most it may asks for no more: %+v after %d requests", end, len(g.hsSrv.hsSeen))
	}
}

// [REQ-488] The time of a run holds for every dataset and not only for those that have a parent: max_run_seconds of the source, or the ceiling of the
// server when that is shorter, ends the read as not complete.
func TestTheTimeOfARunHoldsForEveryDatasetAndTheShorterOfTheSourceAndTheServerIsUsed(t *testing.T) {
	read := func(mutate func(*Reader)) ingest.Completeness {
		g := hsNew(t, hsDoc("", "", hsPageKind(4, 1, true), ""), hsAPI(ingest.PagePage, 10, 4, 1))
		inner := g.hsSrv.hsHandle
		g.hsSrv.hsHandle = func(n int, r hsRequest) hsReply {
			_, _ = g.hsClock.Advance(30 * time.Minute)
			return inner(n, r)
		}
		mutate(g.hsReader)
		pages, err := g.hsRead(ingest.PageOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return hsLast(t, pages).End
	}
	if end := read(func(*Reader) {}); !end.Complete {
		t.Fatalf("three quarters of an hour is inside the limit of two hours: %+v", end)
	}
	if end := read(func(r *Reader) { r.set.maxRun = time.Hour }); end.Complete || !strings.Contains(end.Reason, "max_run_seconds") {
		t.Fatalf("the source's own time: %+v", end)
	}
	if end := read(func(r *Reader) { r.ceil.RunTime = 45 * time.Minute }); end.Complete || !strings.Contains(end.Reason, "the longest it may") {
		t.Fatalf("the server's ceiling when it is shorter: %+v", end)
	}
}

// [REQ-488] The two fields are checked by the definition: a value out of the range is an error and the default is filled in when they are left out.
func TestMaxDatasetBytesAndMaxRunSecondsAreCheckedByTheDefinition(t *testing.T) {
	doc := func(extra string) string {
		return `{"id":"src_api","adapter":"http","connection":{"base_url":"https://api.example.test"` + extra + `},"datasets":[
 {"id":"ds_a","request":{"path":"/a"},"natural_key":["id"],"columns":[{"name":"id"}]}]}`
	}
	def, err := ingest.ParseAdapterSource(strings.NewReader(doc("")))
	if err != nil || def.Connection.MaxDatasetBytes != ingest.DefaultMaxDatasetBytes || def.Connection.MaxRunSeconds != ingest.DefaultMaxRunSeconds {
		t.Fatalf("the defaults: %+v %v", def.Connection, err)
	}
	for _, bad := range []string{`,"max_dataset_bytes":10`, `,"max_run_seconds":7`, `,"max_run_seconds":90000`} {
		if _, err := ingest.ParseAdapterSource(strings.NewReader(doc(bad))); err == nil {
			t.Errorf("%s is out of the range", bad)
		}
	}
	if _, err := ingest.ParseAdapterSource(strings.NewReader(doc(`,"max_dataset_bytes":1048576,"max_run_seconds":3600`))); err != nil {
		t.Fatal(err)
	}
}
