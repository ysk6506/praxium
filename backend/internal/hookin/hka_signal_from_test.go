package hookin_test

import "testing"

// [REQ-1919]
// A signal that is taken tells the sink which webhook it came by and the id of its message (the header Webhook-Id), empty when the sender sent none, so the run the signal
// starts can say where it came from.
func TestHkaASignalTellsTheSinkTheWebhookAndTheMessage(t *testing.T) {
	rig := hkaNew(t)
	token := rig.secrets["header"]
	if got := rig.serve(hkaReq("header", `{}`, map[string]string{"X-Webhook-Token": token, "Webhook-Id": "msg_7"})); got.status != 202 {
		t.Fatalf("a signal: %d %s", got.status, got.body)
	}
	if rig.spy.from != "header/msg_7" {
		t.Errorf("the sink was told %q", rig.spy.from)
	}
	if got := rig.serve(hkaReq("header", `{}`, map[string]string{"X-Webhook-Token": token})); got.status != 202 || rig.spy.from != "header/" {
		t.Errorf("a signal with no message id: %d, the sink was told %q", got.status, rig.spy.from)
	}
}
