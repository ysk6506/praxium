package httpapi_test

import (
	"net/http"
	"testing"
)

// [REQ-313] [REQ-1196] A request that comes with the key of one that is still running is told so with the code of the contract, conflict.request_in_progress,
// which is not conflict.idempotency_key_reused (the key meant for another body): the first is a reason to wait and ask again with the same key, the second
// is a mistake. When the first call is over, the same key and body replay its answer.
func TestAKeyOfARunningCallIsRequestInProgressNotKeyReused(t *testing.T) {
	r := idhNewRig(t, false)
	r.dir.entered, r.dir.held = make(chan struct{}), make(chan struct{})
	const body = `{"name":"grace","display_name":"Grace","roles":["viewer"]}`
	key := []string{"Idempotency-Key", "idh-key-inflight"}
	first := make(chan reply, 1)
	go func() { first <- r.idhSend("POST", "/v1/users", idhAdminToken, body, key...) }()
	<-r.dir.entered
	again := r.idhSend("POST", "/v1/users", idhAdminToken, body, key...)
	if again.status != http.StatusConflict || again.code(t) != "conflict.request_in_progress" {
		t.Fatalf("the same key while the first call runs: %d %s", again.status, again.body)
	}
	other := r.idhSend("POST", "/v1/users", idhAdminToken, `{"name":"heidi","roles":["viewer"]}`, key...)
	if other.status != http.StatusConflict || other.code(t) != "conflict.idempotency_key_reused" {
		t.Fatalf("another body with the key is still a reuse: %d %s", other.status, other.body)
	}
	close(r.dir.held)
	if done := <-first; done.status != http.StatusCreated {
		t.Fatalf("the first call: %d %s", done.status, done.body)
	}
	replay := r.idhSend("POST", "/v1/users", idhAdminToken, body, key...)
	if replay.status != http.StatusCreated || replay.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("after it is over the key replays the answer: %d %s", replay.status, replay.body)
	}
}
