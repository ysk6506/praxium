package hookin_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/hookin"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The webhooks of the kind records (REQ-123, REQ-224): the body is an ingestion envelope, taken the way the entrance of the envelopes takes it.

// hkaRecords is the service a webhook of the kind records hands its envelopes to.
type hkaRecords struct {
	mu     sync.Mutex
	events []string
	envs   []ingest.Envelope
	err    error
}

func (r *hkaRecords) Receive(_ context.Context, source string, env ingest.Envelope, event string) (int64, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return 0, false, r.err
	}
	for i, e := range r.events {
		if e == event {
			return int64(40 + i), true, nil
		}
	}
	r.events = append(r.events, event)
	r.envs = append(r.envs, env)
	return int64(40 + len(r.events) - 1), false, nil
}

const hkaEnvelope = `{"envelope_version":"1","source_id":"crm","dataset_id":"ds_accounts","capture_id":"cap_1","mode":"delta","capture_complete":true,"records":[{"kind":"added","natural_key":"a1","seq":1,"body":{"id":"a1"}}]}`

func hkaWithRecords(t *testing.T, sink *hkaRecords) *hkaRig {
	t.Helper()
	rig := hkaNew(t, func(c *hookin.Config) {
		if sink != nil {
			c.Records = sink
		}
	})
	hk, err := hookin.HookOf(ingest.Webhook{ID: "rec", Kind: ingest.WebhookRecords, Auth: ingest.WebhookAuth{Type: ingest.WebhookAuthHMAC, Profile: ingest.ProfileStandardWebhooks}})
	if err != nil {
		t.Fatal(err)
	}
	rig.spy.mu.Lock()
	rig.spy.hooks[hkaSource+"/rec"] = hk
	rig.spy.mu.Unlock()
	issued, err := rig.svc.IssueWebhookSecret(context.Background(), hkaSource, "rec", "hmac")
	if err != nil {
		t.Fatal(err)
	}
	rig.secrets["rec"] = issued.Value
	return rig
}

// [REQ-123] [REQ-224]
// A webhook of the kind records that is proven hands its envelope to the service with the id of the message as the event; the same message
// again is answered as received before, with the run it made, and no signal is marked.
func TestHkaAnEnvelopeOfAWebhookIsTakenOnceByTheIdOfItsMessage(t *testing.T) {
	sink := &hkaRecords{}
	rig := hkaWithRecords(t, sink)
	first := rig.serve(rig.signed("rec", "msg_1", rig.clock.Now(), hkaEnvelope))
	if first.status != 202 || !strings.Contains(first.body, `"duplicate":false`) || !strings.Contains(first.body, `"run_id":"R-000040"`) || len(sink.envs) != 1 || sink.events[0] != "msg_1" || sink.envs[0].CaptureID != "cap_1" {
		t.Fatalf("an envelope: %d %s %v", first.status, first.body, sink.events)
	}
	again := rig.serve(rig.signed("rec", "msg_1", rig.clock.Now(), hkaEnvelope))
	if again.status != 202 || !strings.Contains(again.body, `"duplicate":true`) || !strings.Contains(again.body, `"run_id":"R-000040"`) || len(sink.envs) != 1 {
		t.Errorf("the same message again: %d %s", again.status, again.body)
	}
	other := rig.serve(rig.signed("rec", "msg_2", rig.clock.Now(), hkaEnvelope))
	if other.status != 202 || !strings.Contains(other.body, `"duplicate":false`) || len(sink.envs) != 2 {
		t.Errorf("another message: %d %s", other.status, other.body)
	}
	if rig.spy.signals.Load() != 0 {
		t.Errorf("a signal was marked for a webhook of records: %d", rig.spy.signals.Load())
	}
}

// [REQ-123]
// What the webhook brings is judged before the service is asked: a body that is not an envelope and an envelope of another source are refused
// with their reasons; a call that was not proven is refused as any other is, and the service is asked of none of them.
func TestHkaABodyThatIsNotAnEnvelopeOfTheSourceIsRefusedAndNotHandedOver(t *testing.T) {
	sink := &hkaRecords{}
	rig := hkaWithRecords(t, sink)
	r := rig.serve(rig.signed("rec", "msg_1", rig.clock.Now(), `{"hello":"world"}`))
	if r.status != 400 || r.code() != "invalid_input.webhook_body" || !strings.Contains(r.body, "not_an_envelope") {
		t.Errorf("not an envelope: %d %s", r.status, r.body)
	}
	r = rig.serve(rig.signed("rec", "msg_2", rig.clock.Now(), strings.Replace(hkaEnvelope, `"source_id":"crm"`, `"source_id":"erp"`, 1)))
	if r.status != 400 || !strings.Contains(r.body, "source_differs") {
		t.Errorf("an envelope of another source: %d %s", r.status, r.body)
	}
	if r := rig.serve(hkaReq("rec", hkaEnvelope, nil)); r.status != 401 {
		t.Errorf("an envelope that is not proven: %d %s", r.status, r.body)
	}
	if len(sink.envs) != 0 {
		t.Errorf("the service was asked: %v", sink.events)
	}
}

// [REQ-224]
// A source that has a run that is not over asks the sender to send again; what the service refuses as invalid is the sender's fault.
func TestHkaARunThatIsOpenAsksTheSenderToSendAgain(t *testing.T) {
	sink := &hkaRecords{err: kernel.Errorf(ingest.CodeRunOpen, "a run is open")}
	rig := hkaWithRecords(t, sink)
	r := rig.serve(rig.signed("rec", "msg_1", rig.clock.Now(), hkaEnvelope))
	if r.status != 503 || r.header.Get("Retry-After") != "30" || r.code() != "stale.run_open" || r.header.Get("Content-Type") == "" {
		t.Errorf("an open run is told with its own code and Retry-After: %d %v %s", r.status, r.header, r.body)
	}
	if !strings.Contains(r.body, "run that is not over") || strings.Contains(r.body, "server.unavailable") {
		t.Errorf("the answer says why the records were not taken: %s", r.body)
	}
	sink.err = kernel.Errorf(kernel.CodeInvalidValue, "no such dataset")
	if r := rig.serve(rig.signed("rec", "msg_2", rig.clock.Now(), hkaEnvelope)); r.status != 400 || !strings.Contains(r.body, "envelope_refused") {
		t.Errorf("an envelope the service refuses: %d %s", r.status, r.body)
	}
}

// [REQ-224]
// An entrance with no service for records does not know a webhook of that kind: it answers as for a webhook that is not there.
func TestHkaWithoutAServiceForRecordsAWebhookOfRecordsIsNotThere(t *testing.T) {
	rig := hkaWithRecords(t, nil)
	got := rig.serve(rig.signed("rec", "msg_1", rig.clock.Now(), hkaEnvelope))
	missing := rig.serve(hkaReq("not-there", hkaEnvelope, nil))
	if got.status != 401 || got.same() != missing.same() {
		t.Errorf("a webhook of records without a service: %d %s, and a missing one: %d %s", got.status, got.body, missing.status, missing.body)
	}
}
