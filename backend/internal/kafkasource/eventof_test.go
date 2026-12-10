package kafkasource

import (
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-1335]
// A message is an event when its value is one JSON object (the number kept as written), and a problem with a reason when it is not: empty, too large, not JSON
// (trailing text too), or JSON that is not an object. The id of the event is where the message is.
func TestEventOfAMessage(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute)
	cases := []struct {
		name, value, reason string
		size                int
	}{
		{name: "an object", value: `{"id":"a","watts":12345678901234567890}`},
		{name: "empty", value: "", reason: "empty"},
		{name: "text", value: "hello", reason: "not_json"},
		{name: "an object and more", value: `{"id":"a"} {"id":"b"}`, reason: "not_json"},
		{name: "a list", value: `[{"id":"a"}]`, reason: "not_json"},
		{name: "null", value: `null`, reason: "not_object"},
		{name: "too large", size: ingest.MaxKafkaMessageBytes + 1, reason: "too_large"},
	}
	for _, c := range cases {
		v := []byte(c.value)
		if c.size > 0 {
			v = []byte(strings.Repeat("x", c.size))
		}
		ev, reason := eventOf(&kgo.Record{Topic: "t", Partition: 3, Offset: 41, Value: v, Timestamp: at}, "ds", now)
		if reason != c.reason {
			t.Errorf("%s: the reason is %q, want %q", c.name, reason, c.reason)
			continue
		}
		if c.reason == "" {
			if ev.ID != "kafka:t:3:41" || ev.Dataset != "ds" || !ev.Observed.Equal(at) || ev.Record["watts"].(interface{ String() string }).String() != "12345678901234567890" {
				t.Errorf("%s: %+v", c.name, ev)
			}
		}
	}
	ev, _ := eventOf(&kgo.Record{Topic: "t", Value: []byte(`{"a":1}`)}, "ds", now)
	if !ev.Observed.Equal(now) {
		t.Errorf("a message with no time is observed when it is read: %v", ev.Observed)
	}
}
