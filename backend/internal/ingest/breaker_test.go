package ingest

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// [REQ-112]
// Five failures in a row cut a source off for the cooldown; then one try is let through, and a try that fails starts the wait over while one
// that works closes the breaker. A success in between starts the count again.
func TestBrkASourceThatFailsAgainAndAgainIsCutOffAndTriedAgain(t *testing.T) {
	t0 := time.Date(2031, 3, 1, 9, 0, 0, 0, time.UTC)
	b := NewBreaker(0, 0)
	for i := 0; i < BreakerThreshold-1; i++ {
		b.Record("s", false, t0)
	}
	b.Record("s", true, t0) // a success starts the count again
	for i := 0; i < BreakerThreshold-1; i++ {
		b.Record("s", false, t0)
	}
	if ok, _ := b.Allow("s", t0); !ok {
		t.Fatal("a source that failed fewer times in a row than the threshold is cut off")
	}
	b.Record("s", false, t0)
	if ok, until := b.Allow("s", t0.Add(time.Minute)); ok || !until.Equal(t0.Add(BreakerCooldown)) {
		t.Fatalf("the fifth failure in a row: allowed=%v until=%v", ok, until)
	}
	if _, open := b.Open("s", t0.Add(time.Minute)); !open {
		t.Error("Open says a source that is cut off is not")
	}
	if _, open := b.Open("other", t0); open {
		t.Error("a source that never failed is cut off")
	}
	later := t0.Add(BreakerCooldown)
	if ok, _ := b.Allow("s", later); !ok {
		t.Fatal("the try after the wait is not let through")
	}
	if ok, _ := b.Allow("s", later); ok {
		t.Error("a second try is let through while the first is out")
	}
	b.Record("s", false, later) // the try failed: the wait starts over
	if ok, until := b.Allow("s", later.Add(time.Minute)); ok || !until.Equal(later.Add(BreakerCooldown)) {
		t.Errorf("after a try that failed: allowed=%v until=%v", ok, until)
	}
	again := later.Add(BreakerCooldown)
	if ok, _ := b.Allow("s", again); !ok {
		t.Fatal("the next try is not let through")
	}
	b.Record("s", true, again)
	if ok, _ := b.Allow("s", again); !ok {
		t.Error("a try that worked did not close the breaker")
	}
}

// [REQ-112]
// A window is a time of day (UTC) on some days; one that goes over midnight belongs to the day it begins on; no window is any time.
func TestBrkWindowsSayWhenASourceMayBeRead(t *testing.T) {
	monday := time.Date(2031, 3, 3, 0, 0, 0, 0, time.UTC)
	if monday.Weekday() != time.Monday {
		t.Fatal("the day of the test is not a monday")
	}
	at := func(day, hm string) time.Time {
		offset := map[string]int{"mon": 0, "tue": 1, "sat": 5, "sun": 6}[day]
		ts, err := time.Parse("15:04", hm)
		if err != nil {
			t.Fatal(err)
		}
		return monday.AddDate(0, 0, offset).Add(time.Duration(ts.Hour())*time.Hour + time.Duration(ts.Minute())*time.Minute)
	}
	if !InWindows(nil, at("mon", "03:00")) {
		t.Error("no window is any time")
	}
	day := []Window{{From: "10:00", To: "12:00"}}
	for hm, want := range map[string]bool{"09:59": false, "10:00": true, "11:59": true, "12:00": false} {
		if got := InWindows(day, at("tue", hm)); got != want {
			t.Errorf("10:00 to 12:00 at %s: %v", hm, got)
		}
	}
	night := []Window{{Days: []string{"Sat"}, From: "22:00", To: "06:00"}}
	for _, c := range []struct {
		day, hm string
		want    bool
	}{{"sat", "21:59", false}, {"sat", "22:00", true}, {"sun", "05:59", true}, {"sun", "06:00", false}, {"sun", "22:30", false}, {"mon", "03:00", false}, {"sat", "03:00", false}} {
		if got := InWindows(night, at(c.day, c.hm)); got != c.want {
			t.Errorf("a night window of saturday at %s %s: %v", c.day, c.hm, got)
		}
	}
	if !InWindows([]Window{{From: "01:00", To: "02:00"}, {From: "10:00", To: "12:00"}}, at("mon", "10:30")) {
		t.Error("the second of two windows is not looked at")
	}
}

// [REQ-112]
// A definition with windows is read, and a window that is wrong is refused with its own code at its own place.
func TestBrkWindowsOfADefinitionAreChecked(t *testing.T) {
	ok := adpSwap(t, adpPG, `"adapter":"postgres"`, `"adapter":"postgres","windows":[{"days":["mon","sat"],"from":"22:00","to":"06:00"}]`)
	src, err := ParseAdapterSource(strings.NewReader(ok))
	if err != nil || len(src.Windows) != 1 || src.Windows[0].To != "06:00" {
		t.Fatalf("%v, %+v", err, src.Windows)
	}
	for _, c := range []struct{ name, w, pointer string }{
		{"time", `{"from":"25:00","to":"06:00"}`, "/windows/0/from"},
		{"no end", `{"from":"01:00","to":"6"}`, "/windows/0/to"},
		{"empty", `{"from":"01:00","to":"01:00"}`, "/windows/0/to"},
		{"day", `{"days":["monday"],"from":"01:00","to":"02:00"}`, "/windows/0/days/0"},
	} {
		doc := adpSwap(t, adpPG, `"adapter":"postgres"`, `"adapter":"postgres","windows":[`+c.w+`]`)
		_, err := ParseAdapterSource(strings.NewReader(doc))
		de, found := DefinitionErrorsOf(err)
		if !found || !slices.ContainsFunc(de.List, func(e DefinitionError) bool { return e.Code == "source.window.invalid" && e.Pointer == c.pointer }) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
