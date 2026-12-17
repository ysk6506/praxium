package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// wfbSignalHooks is the one webhook of the sources of these tests: a signal, told by a token in a header.
const wfbSignalHooks = `{"id":"nudge","kind":"signal","auth":{"type":"header_token"}}`

// wfbSignal is the call of a product to the signal webhook of a source: no login, the token and the id of its message in the headers.
func wfbSignal(t *testing.T, ep, source, token, message string) wfbReply {
	t.Helper()
	return wfbCall(t, ep, "POST", "/v1/sources/"+source+"/webhooks/nudge:receive", "", `{"changed":true}`, "X-Webhook-Token", token, "Webhook-Id", message)
}

// wfbFirstSignal sends the signal until the entrance knows the webhook (it reads the definitions a few seconds after they are saved) and answers something but 401.
func wfbFirstSignal(t *testing.T, ep, source, token, message string) wfbReply {
	t.Helper()
	var got wfbReply
	for i := 0; i < 60; i++ {
		if got = wfbSignal(t, ep, source, token, message); got.status != http.StatusUnauthorized {
			return got
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("the entrance never took the signal of a key issued over REST: %d %s", got.status, got.text)
	return got
}

// wfbRunsOf lists the runs of a source, newest first.
func wfbRunsOf(t *testing.T, ep, token, source string) []map[string]any {
	t.Helper()
	got := wfbCall(t, ep, "GET", "/v1/sync-runs?filter[source_id][equals]="+source+"&limit=50", token, "")
	wfbWant(t, "the runs of "+source, got, 200)
	rows, _ := got.at("data").([]any)
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.(map[string]any))
	}
	return out
}

// wfbSourceSignal is what the source says of its signals.
func wfbSourceSignal(t *testing.T, ep, token, source string) map[string]any {
	t.Helper()
	got := wfbCall(t, ep, "GET", "/v1/sources/"+source, token, "")
	wfbWant(t, "the source "+source, got, 200)
	sg, _ := got.at("data", "signal").(map[string]any)
	if sg == nil {
		t.Fatalf("a source with a webhook of the kind signal says what it knows of its signals: %s", got.text)
	}
	return sg
}

// wfbWait polls the condition once a second for a minute.
func wfbWait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 90; i++ {
		if cond() {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("timed out: %s", what)
}

// [REQ-1919] [REQ-1925]
// A signal over REST from a new installation, nothing but REST after the first administrator: a signal of a key issued over REST starts a run of its source through the
// same start as any run (the first run of a source of a high grade waits for its review), and the run says it was a signal and which message; signals that come while that
// run is open are one signal that waits (the source says so, with where it came from) and start no run; when the run is over one more run follows, and no more, whatever the
// number of signals; the audit has a line for each run a signal started; and a source that its windows keep from running takes the signal, starts no run, and says on the source
// why.
func TestWfbASignalStartsARunAndSignalsDuringARunMakeOneMoreAndARefusedRunIsOnTheSource(t *testing.T) {
	rig := wfbSourceRigOf(t, wfbSignalHooks, true)
	ep, root := rig.endpoint, rig.root
	ops := wfbUser(t, ep, root, "ops", "operator")
	issued := wfbCall(t, ep, "POST", "/v1/sources/src_api/webhook-keys", root, `{"webhook_id":"nudge"}`)
	wfbWant(t, "issue the token", issued, http.StatusCreated)
	token, _ := issued.at("data", "secret").(string)

	// the first signal starts the first run, which waits for its review: the run is open
	got := wfbFirstSignal(t, ep, "src_api", token, "sig_1")
	wfbWant(t, "the first signal", got, http.StatusAccepted)
	if got.at("data", "accepted") != true || got.at("data", "run_id") != nil {
		t.Fatalf("the answer is the acknowledgement of the signal, not a run: %s", got.text)
	}
	var first map[string]any
	wfbWait(t, "the run of the first signal", func() bool {
		if runs := wfbRunsOf(t, ep, ops, "src_api"); len(runs) > 0 {
			first = runs[0]
		}
		return first != nil
	})
	if first["trigger"] != "webhook_signal" || first["trigger_ref"] != "nudge/sig_1" || first["source_id"] != "src_api" {
		t.Fatalf("the run says it was started by a signal and by which message: %v", first)
	}
	firstID, _ := first["id"].(string)
	wfbWait(t, "the first run waits for its review", func() bool {
		r := wfbCall(t, ep, "GET", "/v1/sync-runs/"+firstID, ops, "")
		return r.at("data", "stage") == "awaiting_confirmation"
	})

	// signals while the run is open are one that waits
	for _, id := range []string{"sig_2", "sig_3", "sig_4"} {
		wfbWant(t, "a signal during the run", wfbSignal(t, ep, "src_api", token, id), http.StatusAccepted)
	}
	again := wfbSignal(t, ep, "src_api", token, "sig_2")
	wfbWant(t, "a signal sent again", again, http.StatusAccepted)
	if again.at("data", "duplicate") != true || again.at("data", "accepted") != true || got.at("data", "duplicate") != false {
		t.Fatalf("the same Webhook-Id again is a duplicate, and the first was not: %s %s", got.text, again.text)
	}
	time.Sleep(3 * time.Second)
	if runs := wfbRunsOf(t, ep, ops, "src_api"); len(runs) != 1 {
		t.Fatalf("signals during an open run start no run: %d runs", len(runs))
	}
	sg := wfbSourceSignal(t, ep, ops, "src_api")
	if sg["pending"] != true || sg["pending_ref"] != "nudge/sig_2" || sg["pending_since"] == nil || sg["last_refusal"] != nil {
		t.Fatalf("the three signals are one that waits, from the first of them, and an open run is no refusal: %v", sg)
	}

	// the run is confirmed; one more run follows when the window since the start of the first has passed, and no more
	wfbWant(t, "confirm the first run", wfbCall(t, ep, "POST", "/v1/sync-runs/"+firstID+":confirm", ops, ""), http.StatusAccepted)
	wfbWaitRun(t, ep, ops, firstID)
	var second map[string]any
	wfbWait(t, "the run that follows", func() bool {
		if runs := wfbRunsOf(t, ep, ops, "src_api"); len(runs) >= 2 {
			second = runs[0]
		}
		return second != nil
	})
	if second["trigger"] != "webhook_signal" || second["trigger_ref"] != "nudge/sig_2" || second["id"] == firstID {
		t.Fatalf("the run that follows answers the signals that waited: %v", second)
	}
	wfbWaitRun(t, ep, ops, second["id"].(string))
	time.Sleep(14 * time.Second) // longer than the window: a third run would have started by now
	if runs := wfbRunsOf(t, ep, ops, "src_api"); len(runs) != 2 {
		t.Fatalf("four signals made two runs and no more: %d runs", len(runs))
	}
	if sg := wfbSourceSignal(t, ep, ops, "src_api"); sg["pending"] != false || sg["pending_ref"] != nil || sg["last_refusal"] != nil {
		t.Fatalf("nothing waits: %v", sg)
	}

	// each run a signal started is in the audit with where it came from, and no value of the call
	audit := wfbCall(t, ep, "GET", "/v1/audit-records?limit=200", root, "")
	wfbWant(t, "the audit", audit, 200)
	if strings.Count(audit.text, "webhook_signal_run") < 2 || !strings.Contains(audit.text, "nudge/sig_1") || !strings.Contains(audit.text, "nudge/sig_2") {
		t.Fatalf("the audit says which runs the signals started: %s", audit.text)
	}
	if strings.Contains(audit.text, token) || strings.Contains(rig.stderr(), token) {
		t.Fatalf("the token of the webhook is in the audit or the log")
	}

	// a source its windows keep from running: the signal is taken, no run starts, and the source says why
	day := [...]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}[(int(wfbNow().UTC().Weekday())+3)%7]
	editor := wfbUser(t, ep, root, "ed2", "editor", "operator")
	boss := wfbUser(t, ep, root, "boss2", "admin", "approver")
	peer := wfbUser(t, ep, root, "peer2", "approver")
	windows := `"windows":[{"days":["` + day + `"],"from":"00:00","to":"23:59"}],`
	wfbDefine(t, ep, "/v1/source-definitions", wfbSourceJSONOf("src_win", rig.base, wfbSignalHooks, windows), editor, boss, peer)
	wfbDefine(t, ep, "/v1/mapping-definitions", impMapping("src_win", impFeed("f_src_win", "ds_servers")), editor, boss, peer)
	key := wfbCall(t, ep, "POST", "/v1/sources/src_win/webhook-keys", root, `{"webhook_id":"nudge"}`)
	wfbWant(t, "issue the token of the second source", key, http.StatusCreated)
	other, _ := key.at("data", "secret").(string)
	wfbWant(t, "a signal of a source outside its windows", wfbFirstSignal(t, ep, "src_win", other, "sig_9"), http.StatusAccepted)
	wfbWait(t, "the source says why no run started", func() bool {
		refusal, _ := wfbSourceSignal(t, ep, ops, "src_win")["last_refusal"].(map[string]any)
		return refusal != nil && refusal["code"] == "ingest_source_outside_window" && refusal["message"] != ""
	})
	if sg := wfbSourceSignal(t, ep, ops, "src_win"); sg["pending"] != true || sg["pending_ref"] != "nudge/sig_9" {
		t.Fatalf("the signal waits for the window: %v", sg)
	}
	if runs := wfbRunsOf(t, ep, ops, "src_win"); len(runs) != 0 {
		t.Fatalf("a source outside its windows starts no run: %d", len(runs))
	}
	if again := wfbCall(t, ep, "GET", "/v1/audit-records?limit=200", root, ""); !strings.Contains(again.text, "webhook_signal_refused") || !strings.Contains(again.text, "ingest_source_outside_window") {
		t.Fatalf("the refusal is in the audit: %s", again.text)
	}
}
