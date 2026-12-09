package ingest

import (
	"strings"
	"testing"
	"time"
)

// [REQ-121] [REQ-124]
// The schedule of a source is an interval of a minute to 31 days and a way to apply the run (auto or after_review); a schedule that is
// wrong is refused as the wrong kind of value at its field, and the schedule is a change of the mapping, which asks nothing of the source.
func TestRvwTheScheduleOfASourceIsChecked(t *testing.T) {
	const base = `{"id":"s","adapter":"file","schedule":%s,"datasets":[{"id":"d","parser":"csv","natural_key":["a"],"columns":[{"name":"a"}]}]}`
	parse := func(schedule string) (Source, error) {
		return ParseSource(strings.NewReader(strings.Replace(base, "%s", schedule, 1)))
	}
	src, err := parse(`{"every":"15m"}`)
	if err != nil || src.Schedule == nil || src.Schedule.EveryDuration() != 15*time.Minute {
		t.Fatalf("a schedule of 15 minutes: %+v %v", src.Schedule, err)
	}
	if src, err = parse(`{"every":"6h","apply":"after_review"}`); err != nil || src.Schedule.Apply != "after_review" {
		t.Fatalf("a schedule that is applied after the review: %+v %v", src.Schedule, err)
	}
	for _, bad := range []struct{ schedule, field string }{
		{`{"every":"30s"}`, "schedule.every"}, {`{"every":"often"}`, "schedule.every"}, {`{"every":""}`, "schedule.every"},
		{`{"every":"800h"}`, "schedule.every"}, {`{"every":"1h","apply":"maybe"}`, "schedule.apply"},
	} {
		if _, err := parse(bad.schedule); err == nil || !strings.Contains(err.Error(), bad.field) {
			t.Errorf("%s was accepted or refused for another field: %v", bad.schedule, err)
		}
	}
	before, _ := parse(`{"every":"15m"}`)
	after, _ := parse(`{"every":"1h"}`)
	if got := ClassifyChange(before, after); got.Kind != ChangeMapping {
		t.Errorf("a change of the schedule is a change of the %s: %v", got.Kind, got.Reasons)
	}
}
