package ingest

import (
	"strings"
	"testing"
	"time"
)

// [REQ-224]
// The push of a source is shut when the definition has none; its window of the ids of events is from an hour to 90 days and is a week when
// it is left out; opening it or changing it is a change of the connection, since it lets something in.
func TestPshThePushOfASourceIsShutByDefaultItsWindowIsCheckedAndOpeningItIsAChangeOfTheConnection(t *testing.T) {
	const base = `{"id":"s","adapter":"file"%s,"datasets":[{"id":"d","parser":"csv","natural_key":["a"],"columns":[{"name":"a"}]}]}`
	parse := func(push string) (Source, error) {
		return ParseSource(strings.NewReader(strings.Replace(base, "%s", push, 1)))
	}
	shut, err := parse(``)
	if err != nil || shut.Push != nil {
		t.Fatalf("a source with no push: %+v %v", shut.Push, err)
	}
	open, err := parse(`,"push":{"enabled":true}`)
	if err != nil || open.Push == nil || !open.Push.Enabled || open.Push.Window() != 7*24*time.Hour {
		t.Fatalf("an open push: %+v %v", open.Push, err)
	}
	if two, err := parse(`,"push":{"enabled":true,"dedupe_window":"48h"}`); err != nil || two.Push.Window() != 48*time.Hour {
		t.Fatalf("a window of 48 hours: %+v %v", two.Push, err)
	}
	for _, bad := range []string{`"dedupe_window":"1m"`, `"dedupe_window":"3000h"`, `"dedupe_window":"week"`} {
		if _, err := parse(`,"push":{"enabled":true,` + bad + `}`); err == nil || !strings.Contains(err.Error(), "push.dedupe_window") {
			t.Errorf("%s was accepted or refused for another field: %v", bad, err)
		}
	}
	if got := ClassifyChange(shut, open); got.Kind != ChangeConnection {
		t.Errorf("opening the push is a change of the %s: %v", got.Kind, got.Reasons)
	}
	if got := ClassifyChange(open, shut); got.Kind != ChangeConnection {
		t.Errorf("shutting the push is a change of the %s: %v", got.Kind, got.Reasons)
	}
}

// [REQ-123]
// A webhook of the kind records is a definition that is accepted: it carries an envelope in its body and opens the push of its source; the
// kind alarms is the one that has no way to be handled yet (the table of the adapters has its row).
func TestPshAWebhookOfTheKindRecordsIsADefinition(t *testing.T) {
	doc := adpSwap(t, adpHTTP, `"datasets"`, `"webhooks":[{"id":"w","kind":"records","auth":{"type":"hmac"}}],"datasets"`)
	if _, err := ParseAdapterSource(strings.NewReader(doc)); err != nil {
		t.Errorf("a webhook of records: %v", err)
	}
	doc = adpSwap(t, adpHTTP, `"datasets"`, `"webhooks":[{"id":"w","kind":"records","auth":{"type":"url_token"}}],"datasets"`)
	if _, err := ParseAdapterSource(strings.NewReader(doc)); err == nil {
		t.Error("a webhook of records proved by a token in the address was accepted")
	}
}
