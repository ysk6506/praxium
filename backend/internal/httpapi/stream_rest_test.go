package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the entrance of the changes of a stream (REQ-1290, ADR-0227) over the fake service of the runs with the call of the stream added. Every helper
// and type here starts with stf.

type stfFake struct {
	*irFake
	got []stfPush
	err error
}

type stfPush struct {
	KG, Source string
	Events     []ingestsvc.ChangeEvent
}

func (f *stfFake) PushEvents(_ context.Context, kg, source string, events []ingestsvc.ChangeEvent) (ingestsvc.StreamPushResult, error) {
	f.got = append(f.got, stfPush{kg, source, events})
	if f.err != nil {
		return ingestsvc.StreamPushResult{}, f.err
	}
	return ingestsvc.StreamPushResult{Accepted: len(events) - 1, Duplicate: 1}, nil
}

const stfTarget = "/v1/sources/src_inventory/datasets/ds_power/change-events"

func stfServer(t *testing.T, role access.Role) (*stfFake, *irEnv) {
	f := &stfFake{irFake: irNewFake()}
	return f, irServer(t, f, role)
}

func (e *irEnv) stfPush(body, contentType string) reply {
	e.t.Helper()
	return e.send(sample{method: http.MethodPost, target: stfTarget, body: body}, true, "Content-Type", contentType)
}

const stfArray = `[{"event_id":"ev-1","observed_at":"2030-01-01T10:00:00Z","record":{"asset_id":"a-1","power":"on"}},{"event_id":"ev-2","record":{"asset_id":"a-2","power":"off"}}]`

// [REQ-1290]
// An ingester has its events received: 202 with what was new and what was seen already, the events as the service gets them (the dataset from the path,
// the observed time as it was given), an answer that fits the contract and one audit line for the minute; a caller of another role is refused before the service is asked.
func TestStfEventsAreReceivedFromAnIngesterAndRefusedFromOtherRoles(t *testing.T) {
	f, e := stfServer(t, access.RoleIngester)
	r := e.stfPush(stfArray, "application/json")
	e.irFits("POST", "/v1/sources/{source_id}/datasets/{dataset_id}/change-events", r)
	data := irData(t, r)
	if r.status != http.StatusAccepted || data["accepted"] != 1.0 || data["duplicate"] != 1.0 || data["source_id"] != "src_inventory" || data["dataset_id"] != "ds_power" {
		t.Fatalf("a push: %d %s", r.status, r.body)
	}
	if len(f.got) != 1 || len(f.got[0].Events) != 2 || f.got[0].Source != "src_inventory" || f.got[0].Events[0].Dataset != "ds_power" || f.got[0].Events[0].ID != "ev-1" ||
		!f.got[0].Events[0].Observed.Equal(time.Date(2030, 1, 1, 10, 0, 0, 0, time.UTC)) || !f.got[0].Events[1].Observed.IsZero() {
		t.Fatalf("the service was asked %+v", f.got)
	}
	e.server.FlushStreamAudit() // the audit line of a minute is written when the minute is over (ADR-0228)
	if !strings.Contains(e.logs.String(), `"event":"stream_events_received"`) {
		t.Errorf("no audit line: %s", e.logs.String())
	}
	for _, role := range []access.Role{access.RoleViewer, access.RoleOperator, access.RoleAdmin} {
		f2, e2 := stfServer(t, role)
		if r := e2.stfPush(stfArray, "application/json"); r.status != http.StatusForbidden || len(f2.got) != 0 {
			t.Errorf("%s pushes changes: %d %s", role, r.status, r.body)
		}
	}
}

// [REQ-1290]
// A line of NDJSON is an event as an element of the array is, a body that is neither is refused, and so are none and too many; the service is not asked.
func TestStfNDJSONAndTheLimitsOfAPush(t *testing.T) {
	f, e := stfServer(t, access.RoleIngester)
	nd := `{"event_id":"ev-1","record":{"asset_id":"a-1","power":"on"}}` + "\n" + `{"event_id":"ev-2","record":{"asset_id":"a-2","power":"off"}}` + "\n"
	r := e.stfPush(nd, "application/x-ndjson")
	if r.status != http.StatusAccepted || len(f.got) != 1 || len(f.got[0].Events) != 2 {
		t.Fatalf("ndjson: %d %s %+v", r.status, r.body, f.got)
	}
	f.got = nil
	many := make([]string, ingestsvc.MaxStreamPush+1)
	for i := range many {
		many[i] = `{"event_id":"ev-` + itoa(int64(i)) + `","record":{}}`
	}
	for name, body := range map[string]string{"none": `[]`, "not json": `nope`, "an object": `{"event_id":"x"}`, "too many": "[" + strings.Join(many, ",") + "]"} {
		r := e.stfPush(body, "application/json")
		e.irFits("POST", "/v1/sources/{source_id}/datasets/{dataset_id}/change-events", r)
		if r.status < 400 || r.status >= 500 || len(f.got) != 0 {
			t.Errorf("%s: %d %s %+v", name, r.status, r.body, f.got)
		}
	}
	big := `[{"event_id":"ev-1","record":{"pad":"` + strings.Repeat("a", 5<<20) + `"}}]`
	if r := e.stfPush(big, "application/json"); r.status != http.StatusRequestEntityTooLarge || len(f.got) != 0 {
		t.Errorf("a large body: %d", r.status)
	}
}

// [REQ-1290]
// A full buffer is said with 429 and the time to wait in Retry-After; a source that takes no push, a dataset it does not have and a server that keeps the
// events nowhere are said in the words of the contract.
func TestStfAFullBufferAndTheOtherRefusalsAreSaidInTheWordsOfTheContract(t *testing.T) {
	f, e := stfServer(t, access.RoleIngester)
	f.err = &ingestsvc.StreamFullError{RetryAfter: 7 * time.Second, Which: "source"}
	r := e.stfPush(stfArray, "application/json")
	e.irFits("POST", "/v1/sources/{source_id}/datasets/{dataset_id}/change-events", r)
	if r.status != http.StatusTooManyRequests || r.code(t) != "rate_limited.ingest_stream_full" || r.header.Get("Retry-After") != "7" || irParams(t, r)["limit_kind"] != "source" {
		t.Errorf("a full buffer: %d %v %s", r.status, r.header, r.body)
	}
	f.err = kernel.Errorf(ingestsvc.CodePushClosed, "the source takes no push")
	if r := e.stfPush(stfArray, "application/json"); r.status != http.StatusConflict || irParams(t, r)["reason"] != "push_closed" {
		t.Errorf("a closed push: %d %s", r.status, r.body)
	}
	f.err = kernel.Errorf(ingestsvc.CodePushDataset, "no such dataset")
	if r := e.stfPush(stfArray, "application/json"); r.status != http.StatusNotFound || irParams(t, r)["resource"] != "dataset" {
		t.Errorf("an unknown dataset: %d %s", r.status, r.body)
	}
	f.err = kernel.Errorf(ingestsvc.CodeStreamUnsupported, "no buffer")
	r = e.stfPush(stfArray, "application/json")
	e.irFits("POST", "/v1/sources/{source_id}/datasets/{dataset_id}/change-events", r)
	if r.status != http.StatusNotImplemented && r.status != http.StatusServiceUnavailable {
		t.Errorf("a server without a buffer: %d %s", r.status, r.body)
	}
}
