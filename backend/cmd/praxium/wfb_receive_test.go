package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// wfbReceiveHooks are the webhooks of the source the entrance is tried on: one that carries envelopes and is signed, one that only signals and is told by a token.
const wfbReceiveHooks = `{"id":"feed","kind":"records","auth":{"type":"hmac","profile":"standard_webhooks"}},{"id":"nudge","kind":"signal","auth":{"type":"header_token"}}`

// wfbSign is the signature a sender makes of a message of the profile standard_webhooks with the key it was given (whsec_ and the key in base64).
func wfbSign(secret, message string) string {
	key, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	m := hmac.New(sha256.New, key)
	m.Write([]byte(message))
	return "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// wfbReceive is the call of a product to a webhook: no login, and the proof in the headers.
func wfbReceive(t *testing.T, ep, hook string, body string, headers ...string) wfbReply {
	t.Helper()
	return wfbCall(t, ep, "POST", "/v1/sources/src_api/webhooks/"+hook+":receive", "", body, headers...)
}

// wfbNow is the time of the senders of these tests: the server of them runs on the real clock, since a signature is good for a window of it.
func wfbNow() time.Time { return kernel.SystemClock{}.Now() }

// wfbSigned is the call of a product that signs the message with its key at a time.
func wfbSigned(t *testing.T, ep, secret, id string, at time.Time, body string) wfbReply {
	t.Helper()
	ts := strconv.FormatInt(at.Unix(), 10)
	return wfbReceive(t, ep, "feed", body, "Webhook-Id", id, "Webhook-Timestamp", ts, "Webhook-Signature", wfbSign(secret, id+"."+ts+"."+body))
}

// wfbEnvelope is an envelope of one record of the dataset of the source, that the webhook brings.
func wfbEnvelope(capture, key string) string {
	return fmt.Sprintf(`{"envelope_version":"1","source_id":"src_api","dataset_id":"ds_servers","capture_id":%q,"mode":"delta","capture_complete":true,`+
		`"records":[{"kind":"added","natural_key":%q,"seq":1,"body":{"Id":%q,"Serial":"sn-%s","Rack":"RK-9","Owner":"ops-9@example.test","ApiToken":"tok-9","Memo":"pushed"}}]}`, capture, key, key, key)
}

// wfbRefusedProof holds the answer to be the one answer every call that is not proven gets: 401 with the code of the webhook, and nothing of why.
func wfbRefusedProof(t *testing.T, what string, r wfbReply) {
	t.Helper()
	if r.status != http.StatusUnauthorized || r.at("code") != "auth.webhook_invalid" {
		t.Fatalf("%s: %d %s, want 401 auth.webhook_invalid", what, r.status, r.text)
	}
}

// wfbFirstDelivery sends the message until the entrance knows the webhook (it reads the definitions a few seconds after they are saved) and answers something
// but 401; the 401 of a call that is not known is the one of a call that is not proven, so only a proven call tells that the entrance knows.
func wfbFirstDelivery(t *testing.T, ep, secret, id, body string) wfbReply {
	t.Helper()
	var got wfbReply
	for i := 0; i < 60; i++ {
		if got = wfbSigned(t, ep, secret, id, wfbNow(), body); got.status != http.StatusUnauthorized {
			return got
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("the entrance never took a signed call of a key issued over REST: %d %s", got.status, got.text)
	return got
}

// [REQ-1919] [REQ-1925]
// The entrance of the webhooks from a new installation, nothing but REST after the first administrator: a key issued over REST is the one a signed event is
// proven by and is received into the KG (the run that reads it ends well and its record is read back); the same message sent again is received once; a
// signature of another key, a message that was changed, a time out of the window and a call with no proof are all refused with the one answer; a rotated
// key is good beside the old version until the old is retired, and a retired version is refused at the next call; a key that is deleted is refused; a webhook
// of the kind signal is told by its token; and no value of a key is in the log.
func TestWfbASignedEventOfAKeyIssuedOverRestIsReceived(t *testing.T) {
	rig := wfbSourceRigOf(t, wfbReceiveHooks, true)
	ep, root := rig.endpoint, rig.root
	ops := wfbUser(t, ep, root, "ops", "operator")
	keys := "/v1/sources/src_api/webhook-keys"

	// the history of the definition sets, which `praxium definitions history` reads from the folder, is read over REST: the source and the mapping made two sets
	sets := wfbCall(t, ep, "GET", "/v1/definition-sets", ops, "")
	wfbWant(t, "the sets of the definitions", sets, 200)
	if rows, _ := sets.at("data").([]any); len(rows) < 2 || rows[0].(map[string]any)["set_no"].(float64) <= rows[1].(map[string]any)["set_no"].(float64) || rows[0].(map[string]any)["origin"] == nil || sets.header.Get("ETag") == "" {
		t.Fatalf("the newest set comes first: %s", sets.text)
	}

	issued := wfbCall(t, ep, "POST", keys, root, `{"webhook_id":"feed"}`)
	wfbWant(t, "issue the key of the signed webhook", issued, http.StatusCreated)
	first, _ := issued.at("data", "secret").(string)
	if !strings.HasPrefix(first, "whsec_") {
		t.Fatalf("the key: %s", issued.text)
	}

	// the first event is received, and its run reads the envelope into the KG
	got := wfbFirstDelivery(t, ep, first, "msg_1", wfbEnvelope("cap_1", "SV9"))
	wfbWant(t, "a signed event", got, http.StatusAccepted)
	run, _ := got.at("data", "run_id").(string)
	if got.at("data", "accepted") != true || got.at("data", "duplicate") != false || run == "" || got.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("the answer of a received event: %s", got.text)
	}
	wfbWaitRun(t, ep, ops, run)
	raw := wfbCall(t, ep, "GET", "/v1/kgs/main/sources/src_api/datasets/ds_servers/raw-records", ops, "")
	wfbWant(t, "the records of the dataset", raw, 200)
	if !strings.Contains(raw.text, "SV9") || strings.Contains(raw.text, "RK-9") {
		t.Fatalf("the record the webhook brought is read back, with its masked cell masked: %s", raw.text)
	}

	// the same message again is received once: the answer is the first's
	again := wfbSigned(t, ep, first, "msg_1", wfbNow(), wfbEnvelope("cap_1", "SV9"))
	wfbWant(t, "a replay", again, http.StatusAccepted)
	if again.at("data", "duplicate") != true || again.at("data", "run_id") != run {
		t.Fatalf("a message sent again is received once: %s", again.text)
	}

	// what is not proven is refused with one answer
	other := "whsec_" + base64.StdEncoding.EncodeToString([]byte("a key that was not issued by the server!"))
	body, stale := wfbEnvelope("cap_2", "SV8"), wfbNow().Add(-time.Hour)
	wfbRefusedProof(t, "a signature of another key", wfbSigned(t, ep, other, "msg_2", wfbNow(), body))
	wfbRefusedProof(t, "a time out of the window", wfbSigned(t, ep, first, "msg_2", stale, body))
	ts := strconv.FormatInt(wfbNow().Unix(), 10)
	wfbRefusedProof(t, "a message that was changed", wfbReceive(t, ep, "feed", body+" ", "Webhook-Id", "msg_2", "Webhook-Timestamp", ts, "Webhook-Signature", wfbSign(first, "msg_2."+ts+"."+body)))
	wfbRefusedProof(t, "a call with no proof", wfbReceive(t, ep, "feed", body))
	wfbRefusedProof(t, "a webhook the source does not declare", wfbReceive(t, ep, "nothing", body, "Webhook-Id", "msg_2", "Webhook-Timestamp", ts, "Webhook-Signature", wfbSign(first, "msg_2."+ts+"."+body)))
	// a replay of a signed call whose time has gone out of the window is refused too, though its message was received
	wfbRefusedProof(t, "a replay out of the window", wfbSigned(t, ep, first, "msg_1", stale, wfbEnvelope("cap_1", "SV9")))

	// a rotated key is good beside the old one; a retired version is refused at once
	rotated := wfbCall(t, ep, "POST", keys+"/feed:rotate", root, "")
	wfbWant(t, "rotate", rotated, http.StatusCreated)
	second, _ := rotated.at("data", "secret").(string)
	viaOld := wfbSigned(t, ep, first, "msg_2", wfbNow(), body)
	wfbWant(t, "the old version beside the new", viaOld, http.StatusAccepted)
	wfbWaitRun(t, ep, ops, viaOld.at("data", "run_id").(string))
	wfbWant(t, "retire the old version", wfbCall(t, ep, "POST", keys+"/feed/versions/1:retire", root, ""), 200)
	wfbRefusedProof(t, "a retired version", wfbSigned(t, ep, first, "msg_3", wfbNow(), wfbEnvelope("cap_3", "SV7")))
	viaNew := wfbSigned(t, ep, second, "msg_3", wfbNow(), wfbEnvelope("cap_3", "SV7"))
	wfbWant(t, "the new version", viaNew, http.StatusAccepted)
	wfbWaitRun(t, ep, ops, viaNew.at("data", "run_id").(string))

	// a key that is deleted proves nothing
	wfbWant(t, "delete the key", wfbCall(t, ep, "DELETE", keys+"/feed", root, "", "If-Match", wfbCall(t, ep, "GET", keys+"/feed", root, "").header.Get("ETag")), 200)
	wfbRefusedProof(t, "a deleted key", wfbSigned(t, ep, second, "msg_4", wfbNow(), wfbEnvelope("cap_4", "SV6")))

	// a webhook of the kind signal is told by its token, and marks that the source changed (it starts no run)
	token := wfbCall(t, ep, "POST", keys, root, `{"webhook_id":"nudge"}`)
	wfbWant(t, "issue the token", token, http.StatusCreated)
	tok, _ := token.at("data", "secret").(string)
	told := wfbReceive(t, ep, "nudge", `{"changed":true}`, "X-Webhook-Token", tok)
	wfbWant(t, "a signal", told, http.StatusAccepted)
	if told.at("data", "accepted") != true || told.at("data", "run_id") != nil {
		t.Fatalf("a signal starts no run: %s", told.text)
	}
	wfbRefusedProof(t, "a wrong token", wfbReceive(t, ep, "nudge", `{"changed":true}`, "X-Webhook-Token", tok+"x"))
	wfbRefusedProof(t, "no token", wfbReceive(t, ep, "nudge", `{"changed":true}`))
	wfbWant(t, "a call of another method", wfbCall(t, ep, "GET", "/v1/sources/src_api/webhooks/nudge:receive", "", ""), http.StatusMethodNotAllowed)

	for _, value := range []string{strings.TrimPrefix(first, "whsec_"), strings.TrimPrefix(second, "whsec_"), tok} {
		if strings.Contains(rig.stderr(), value) {
			t.Fatalf("a value of a key is in the log of the server")
		}
	}
}
