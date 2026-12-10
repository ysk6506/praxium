package ingest

import "time"

// The schedule and the push of a source (ADR-0183, REQ-121, REQ-224): how often the server runs it by itself, and the way pushed records come into it.
// They are fields of Source (definition.go); their checks are the ones of a definition and report as definition.wrong_kind of the field.

// Schedule is how often the server runs a source by itself. Every is a duration of a minute or more and at most 31 days, as Go writes
// one ("15m", "6h", "24h"); the next run is due that long after the last run of the source started, whoever started it. Apply is how the
// run is applied: auto (the default) or after_review. A run that a schedule starts and a safeguard stops waits for a person to confirm
// it instead of ending as canceled (ADR-0183).
type Schedule struct {
	Every string `json:"every"`
	Apply string `json:"apply,omitempty"`
}

// The least and the most a schedule may ask for.
const (
	MinScheduleEvery = time.Minute
	MaxScheduleEvery = 31 * 24 * time.Hour
)

// EveryDuration is the interval of the schedule; it is only the one of a schedule that was checked.
func (sc Schedule) EveryDuration() time.Duration {
	d, _ := time.ParseDuration(sc.Every)
	return d
}

// check says what is wrong with the schedule of the source, as definition.wrong_kind of the field.
func (sc *Schedule) check(c *collector, source string) {
	if sc == nil {
		return
	}
	if d, err := time.ParseDuration(sc.Every); err != nil || d < MinScheduleEvery || d > MaxScheduleEvery {
		c.add(ecDefWrongKind, ptr("schedule", "every"), Params{"field": "schedule.every", "wanted": "a duration from 1m to 744h, such as 15m or 6h", "given": sc.Every, "line": 0},
			"source %s: schedule.every is a duration from 1m to 744h such as 15m or 6h, not %q", source, sc.Every)
	}
	if sc.Apply != "" && sc.Apply != "auto" && sc.Apply != "after_review" {
		c.add(ecDefWrongKind, ptr("schedule", "apply"), Params{"field": "schedule.apply", "wanted": "auto or after_review", "given": sc.Apply, "line": 0},
			"source %s: schedule.apply is auto or after_review, not %q", source, sc.Apply)
	}
}

// Push is the way pushed records come into a source. Enabled opens it; DedupeWindow is how long the id of an event that was received is
// remembered, so that the same event sent again within it is received once ("168h" is the default, 7 days). After it the keys and the hashes
// of the contents keep a record that is sent again from changing anything.
type Push struct {
	Enabled      bool   `json:"enabled"`
	DedupeWindow string `json:"dedupe_window,omitempty"`
}

// The default, the least and the most of the window in which the id of a pushed event is remembered.
const (
	DefaultDedupeWindow = 7 * 24 * time.Hour
	MinDedupeWindow     = time.Hour
	MaxDedupeWindow     = 90 * 24 * time.Hour
)

// Window is the time the id of a pushed event is remembered: the default when none is given.
func (p Push) Window() time.Duration {
	if d, err := time.ParseDuration(p.DedupeWindow); err == nil {
		return d
	}
	return DefaultDedupeWindow
}

// check says what is wrong with the push of the source, as definition.wrong_kind of the field.
func (p *Push) check(c *collector, source string) {
	if p == nil || p.DedupeWindow == "" {
		return
	}
	if d, err := time.ParseDuration(p.DedupeWindow); err != nil || d < MinDedupeWindow || d > MaxDedupeWindow {
		c.add(ecDefWrongKind, ptr("push", "dedupe_window"), Params{"field": "push.dedupe_window", "wanted": "a duration from 1h to 2160h, such as 168h", "given": p.DedupeWindow, "line": 0},
			"source %s: push.dedupe_window is a duration from 1h to 2160h such as 168h, not %q", source, p.DedupeWindow)
	}
}
