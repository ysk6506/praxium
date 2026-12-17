package hookin_test

import (
	"strings"
	"testing"
	"time"
)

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

// [REQ-1919]
// A signal sent again with the Webhook-Id of a message that was taken is answered as a data webhook answers a message it had: accepted, with duplicate true, and the sink is not
// asked again; a message with another id, or none, is a new one; the same id on another webhook is another message.
func TestHkaASignalSentAgainWithTheSameMessageIdIsADuplicate(t *testing.T) {
	rig := hkaNew(t)
	token := rig.secrets["header"]
	send := func(id string) hkaReply {
		h := map[string]string{"X-Webhook-Token": token}
		if id != "" {
			h["Webhook-Id"] = id
		}
		return rig.serve(hkaReq("header", `{}`, h))
	}
	first := send("msg_1")
	if first.status != 202 || !strings.Contains(first.body, `"duplicate":false`) {
		t.Fatalf("the first: %d %s", first.status, first.body)
	}
	again := send("msg_1")
	if again.status != 202 || !strings.Contains(again.body, `"duplicate":true`) || !strings.Contains(again.body, `"accepted":true`) {
		t.Fatalf("the same message again: %d %s", again.status, again.body)
	}
	if rig.spy.signals.Load() != 1 {
		t.Errorf("the sink was asked %d times for one message", rig.spy.signals.Load())
	}
	for _, id := range []string{"msg_2", "", ""} {
		if got := send(id); got.status != 202 || !strings.Contains(got.body, `"duplicate":false`) {
			t.Errorf("a new message (%q): %d %s", id, got.status, got.body)
		}
	}
	if rig.spy.signals.Load() != 4 {
		t.Errorf("the sink was asked %d times for four messages", rig.spy.signals.Load())
	}
	if _, err := rig.clock.Advance(25 * time.Hour); err != nil {
		t.Fatal(err)
	}
	if got := send("msg_1"); got.status != 202 || !strings.Contains(got.body, `"duplicate":false`) {
		t.Errorf("a message of a day ago is a new one again: %d %s", got.status, got.body)
	}
}
