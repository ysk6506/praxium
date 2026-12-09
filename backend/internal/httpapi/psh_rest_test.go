package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the routes of the envelopes, of the refreshes and of the masks (REQ-123, REQ-224, REQ-225, REQ-238) over the fake service of the
// runs with the three calls added. Every helper and type here starts with psr.

type psrFake struct {
	*irFake
	pushes  []ingest.Envelope
	refresh []psrRefresh
	masks   []psrMask
	err     error
}

type psrRefresh struct {
	KG, Source string
	Targets    []ingest.RefreshTarget
}

type psrMask struct {
	KG, Source, Dataset string
	Keys                []string
}

func (f *psrFake) Push(_ context.Context, _ string, env ingest.Envelope, _ string, _ bool) (ingestsvc.PushResult, error) {
	f.pushes = append(f.pushes, env)
	if f.err != nil {
		return ingestsvc.PushResult{}, f.err
	}
	f.irPut(irRun(9, env.SourceID, "receiving"))
	return ingestsvc.PushResult{Run: 9, Records: len(env.Records), Rejected: 1}, nil
}

func (f *psrFake) Refresh(_ context.Context, kg, source string, targets []ingest.RefreshTarget, _ []string) (ingestsvc.RunID, error) {
	f.refresh = append(f.refresh, psrRefresh{kg, source, targets})
	if f.err != nil {
		return 0, f.err
	}
	f.irPut(irRun(10, source, "receiving"))
	return 10, nil
}

func (f *psrFake) MaskRaw(_ context.Context, kg, source, dataset string, keys []string) (int64, error) {
	f.masks = append(f.masks, psrMask{kg, source, dataset, keys})
	if f.err != nil {
		return 0, f.err
	}
	return int64(len(keys)), nil
}

const psrEnvelope = `{"envelope_version":"1","source_id":"src_inventory","dataset_id":"ds_servers","capture_id":"cap_0007","mode":"delta","capture_complete":true,
 "records":[{"kind":"added","natural_key":"srv-1","seq":1,"body":{"hostname":"srv-1"}},{"kind":"deleted","natural_key":"srv-2","seq":2,"body":{}}]}`

func psrServer(t *testing.T, role access.Role) (*psrFake, *irEnv) {
	f := &psrFake{irFake: irNewFake()}
	return f, irServer(t, f, role)
}

// [REQ-123] [REQ-224]
// An ingester that may push to the source has its envelope received: 202, the run as Location, the counts of what was taken and what was not,
// an answer that fits the contract and one audit line; a caller of another role is refused before the service is asked.
func TestPshAnEnvelopeIsReceivedFromAnIngesterAndRefusedFromOtherRoles(t *testing.T) {
	f, e := psrServer(t, access.RoleIngester)
	r := e.send(sample{method: http.MethodPost, target: "/v1/ingest/envelopes", body: psrEnvelope}, true)
	e.irFits("POST", "/v1/ingest/envelopes", r)
	data := irData(t, r)
	if r.status != http.StatusAccepted || r.header.Get("Location") != "/v1/sync-runs/9" || data["capture_id"] != "cap_0007" || data["accepted"] != 1.0 ||
		data["rejected"] != 1.0 || data["run_id"] != 9.0 || data["duplicate"] != false || len(f.pushes) != 1 || f.pushes[0].SourceID != "src_inventory" {
		t.Fatalf("an envelope: %d %v %s", r.status, r.header, r.body)
	}
	var seen bool
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		seen = seen || strings.Contains(line, `"event":"envelope_received"`) && strings.Contains(line, `"capture_id":"cap_0007"`)
	}
	if !seen {
		t.Errorf("no audit line of the envelope: %s", e.logs.String())
	}
	for _, role := range []access.Role{access.RoleViewer, access.RoleOperator, access.RoleAdmin} {
		f2, e2 := psrServer(t, role)
		if r := e2.send(sample{method: http.MethodPost, target: "/v1/ingest/envelopes", body: psrEnvelope}, true); r.status != http.StatusForbidden || len(f2.pushes) != 0 {
			t.Errorf("%s pushes an envelope: %d %s", role, r.status, r.body)
		}
	}
}

// [REQ-123]
// What is not an envelope, and an envelope that is too large, are refused with their own codes and the service is not asked.
func TestPshAnEnvelopeThatIsNotOneOrIsTooLargeIsRefused(t *testing.T) {
	f, e := psrServer(t, access.RoleIngester)
	r := e.send(sample{method: http.MethodPost, target: "/v1/ingest/envelopes", body: `{"envelope_version":"9"}`}, true)
	e.irFits("POST", "/v1/ingest/envelopes", r)
	if r.status != http.StatusUnprocessableEntity || r.code(t) != "invalid_input.field" {
		t.Errorf("a wrong envelope: %d %s", r.status, r.body)
	}
	big := `{"envelope_version":"1","pad":"` + strings.Repeat("a", ingest.MaxEnvelopeBytes) + `"}`
	r = e.send(sample{method: http.MethodPost, target: "/v1/ingest/envelopes", body: big}, true)
	e.irFits("POST", "/v1/ingest/envelopes", r)
	if r.status != http.StatusRequestEntityTooLarge || r.code(t) != "invalid_input.envelope_too_large" {
		t.Errorf("a large envelope: %d %s", r.status, r.body)
	}
	if len(f.pushes) != 0 {
		t.Errorf("the service was asked: %v", f.pushes)
	}
}

// [REQ-224]
// A source that has not opened the push, and a dataset the source does not have, are said with their own answers.
func TestPshAPushThatTheSourceDoesNotTakeIsSaidInTheWordsOfTheContract(t *testing.T) {
	f, e := psrServer(t, access.RoleIngester)
	f.err = kernel.Errorf(ingestsvc.CodePushClosed, "the source takes no push")
	r := e.send(sample{method: http.MethodPost, target: "/v1/ingest/envelopes", body: psrEnvelope}, true)
	e.irFits("POST", "/v1/ingest/envelopes", r)
	if r.status != http.StatusConflict || r.code(t) != "conflict.state_not_allowed" || irParams(t, r)["reason"] != "push_closed" {
		t.Errorf("a closed push: %d %s", r.status, r.body)
	}
	f.err = kernel.Errorf(ingestsvc.CodePushDataset, "no such dataset")
	r = e.send(sample{method: http.MethodPost, target: "/v1/ingest/envelopes", body: psrEnvelope}, true)
	e.irFits("POST", "/v1/ingest/envelopes", r)
	if r.status != http.StatusNotFound || r.code(t) != "not_found.resource" || irParams(t, r)["resource"] != "dataset" {
		t.Errorf("an unknown dataset: %d %s", r.status, r.body)
	}
}

// [REQ-225]
// An operator's refresh starts a run of the trigger refresh with the keys it names; the answer is the run, as a start of a run is.
func TestPshARefreshStartsARunOfTheRecordsItNames(t *testing.T) {
	f, e := psrServer(t, access.RoleOperator)
	body := `{"source_id":"src_inventory","targets":[{"dataset_id":"ds_servers","keys":["srv-1","srv-2"]}]}`
	r := e.irPost("/v1/kgs/main/refreshes", body, "key-00000001")
	e.irFits("POST", "/v1/kgs/{kg}/refreshes", r)
	if r.status != http.StatusAccepted || r.header.Get("Location") != "/v1/sync-runs/10" || irData(t, r)["id"] != 10.0 || len(f.refresh) != 1 ||
		f.refresh[0].KG != "main" || f.refresh[0].Source != "src_inventory" || len(f.refresh[0].Targets) != 1 || len(f.refresh[0].Targets[0].Keys) != 2 {
		t.Fatalf("a refresh: %d %v %s %+v", r.status, r.header, r.body, f.refresh)
	}
	if r := e.irPost("/v1/kgs/main/refreshes", `{"targets":[]}`, "key-00000002"); r.status != http.StatusUnprocessableEntity {
		t.Errorf("a refresh without a source: %d %s", r.status, r.body)
	}
	for _, role := range []access.Role{access.RoleViewer, access.RoleEditor} {
		_, e2 := psrServer(t, role)
		if r := e2.irPost("/v1/kgs/main/refreshes", body, "key-00000003"); r.status != http.StatusForbidden {
			t.Errorf("%s refreshes: %d", role, r.status)
		}
	}
}

// [REQ-238]
// An administrator's mask needs its reason and puts it in the audit log; a caller who is not an administrator is refused.
func TestPshAMaskNeedsItsReasonAndWritesItInTheAuditLog(t *testing.T) {
	f, e := psrServer(t, access.RoleAdmin)
	body := `{"source_id":"src_inventory","dataset_id":"ds_servers","keys":["srv-1"],"reason":"personal data sent by mistake"}`
	r := e.irPost("/v1/kgs/main/raw-record-masks", body, "key-00000001")
	e.irFits("POST", "/v1/kgs/{kg}/raw-record-masks", r)
	data := irData(t, r)
	if r.status != http.StatusOK || data["masked"] != 1.0 || data["asked"] != 1.0 || len(f.masks) != 1 || f.masks[0].Dataset != "ds_servers" {
		t.Fatalf("a mask: %d %s %+v", r.status, r.body, f.masks)
	}
	if !strings.Contains(e.logs.String(), `"event":"raw_records_masked"`) || !strings.Contains(e.logs.String(), "personal data sent by mistake") {
		t.Errorf("the audit line does not hold the reason: %s", e.logs.String())
	}
	if r := e.irPost("/v1/kgs/main/raw-record-masks", strings.Replace(body, "personal data sent by mistake", " ", 1), "key-00000002"); r.status != http.StatusUnprocessableEntity || len(f.masks) != 1 {
		t.Errorf("a mask without a reason: %d %s", r.status, r.body)
	}
	f2, e2 := psrServer(t, access.RoleOperator)
	if r := e2.irPost("/v1/kgs/main/raw-record-masks", body, "key-00000003"); r.status != http.StatusForbidden || len(f2.masks) != 0 {
		t.Errorf("an operator masks: %d", r.status)
	}
}
