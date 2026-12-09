package ingest

import (
	"slices"
	"strings"
	"time"
)

// The windows of a source (REQ-112, ingestion.md): the times of day a source may be read. A source with none may be read at any time. The
// times are UTC, so that a window does not move with a server's setting.

// Window is a time of day on some days of the week: from is the first minute, to the first minute after it ("22:00" to "06:00" goes over
// midnight, and belongs to the day it begins on). days are mon to sun; none means every day.
type Window struct {
	Days []string `json:"days,omitempty"`
	From string   `json:"from"`
	To   string   `json:"to"`
}

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// minuteOf reads "HH:MM" as the minute of the day, or -1.
func minuteOf(s string) int {
	if len(s) != 5 || s[2] != ':' {
		return -1
	}
	h, m := int(s[0]-'0')*10+int(s[1]-'0'), int(s[3]-'0')*10+int(s[4]-'0')
	for _, i := range []int{0, 1, 3, 4} {
		if s[i] < '0' || s[i] > '9' {
			return -1
		}
	}
	if h > 23 || m > 59 {
		return -1
	}
	return h*60 + m
}

// check says what is wrong in the windows of a source, by pointer.
func checkWindows(c *collector, source string, ws []Window) {
	for i, w := range ws {
		from, to := minuteOf(w.From), minuteOf(w.To)
		switch {
		case from < 0:
			c.add(ecSrcWindow, ptr("windows", i, "from"), Params{"source": source, "reason": "time"}, "source %s: windows[%d].from is a time of day as HH:MM (00:00 to 23:59)", source, i)
		case to < 0:
			c.add(ecSrcWindow, ptr("windows", i, "to"), Params{"source": source, "reason": "time"}, "source %s: windows[%d].to is a time of day as HH:MM (00:00 to 23:59)", source, i)
		case from == to:
			c.add(ecSrcWindow, ptr("windows", i, "to"), Params{"source": source, "reason": "empty"}, "source %s: windows[%d] begins and ends at the same time", source, i)
		}
		for j, d := range w.Days {
			if !slices.Contains(weekdays, strings.ToLower(d)) {
				c.add(ecSrcWindow, ptr("windows", i, "days", j), Params{"source": source, "reason": "day"}, "source %s: windows[%d].days has %q, which is not mon, tue, wed, thu, fri, sat or sun", source, i, d)
			}
		}
	}
}

// InWindows says whether a source with these windows may be read at t. No window is any time.
func InWindows(ws []Window, t time.Time) bool {
	if len(ws) == 0 {
		return true
	}
	t = t.UTC()
	return slices.ContainsFunc(ws, func(w Window) bool { return w.holds(t) })
}

// holds says whether t is inside the window. A window with a time that is not one holds nothing (the definition is refused before that).
func (w Window) holds(t time.Time) bool {
	from, to := minuteOf(w.From), minuteOf(w.To)
	if from < 0 || to < 0 || from == to {
		return false
	}
	m, day, before := t.Hour()*60+t.Minute(), int(t.Weekday()), int((t.Weekday()+6)%7)
	if from < to {
		return w.onDay(day) && m >= from && m < to
	}
	return w.onDay(day) && m >= from || w.onDay(before) && m < to
}

// onDay says whether the window is on a day of the week (0 is sunday): no days is every day.
func (w Window) onDay(d int) bool {
	return len(w.Days) == 0 || slices.Contains(lower(w.Days), weekdays[d])
}

func lower(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}
