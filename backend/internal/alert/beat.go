package alert

import (
	"context"
	"encoding/json"
	"strconv"
	"time"
)

// The heartbeat (ADR-0013 decision 11, REQ-1242): each route is told, every interval, that the way alerts go is alive, with the answer to whether it is
// well. A receiver that gets beats can tell "no alert came because nothing is wrong" from "no alert came because the way is down" by the beats stopping or
// saying they are not well. A beat is sent once and never tried again: the next one is the retry, and a beat that is late is the signal.

// DefaultBeatEvery is how often a beat is sent (an assumption, to measure in the closed beta).
const DefaultBeatEvery = 5 * time.Minute

// The statuses a beat says.
const (
	BeatOK       = "ok"
	BeatDegraded = "degraded"
)

// The reasons a beat says it is not well.
const (
	// ReasonEngineStalled is the processing of the transitions that has not gone through for longer than three intervals.
	ReasonEngineStalled = "engine_stalled"
	// ReasonStoreUnavailable is the store of the alerts that could not be read or written.
	ReasonStoreUnavailable = "store_unavailable"
)

// beatBody is what a beat carries: the slot of time it is for, so that a receiver that gets the same slot twice takes it as one.
func beatBody(route string, at time.Time, every time.Duration, status, reason string) (key string, body []byte) {
	slot := at.Unix() / int64(every.Seconds())
	m := map[string]any{"type": EventHeartbeat, "route": route, "at": at.UTC().Format(time.RFC3339), "interval_seconds": int(every.Seconds()), "status": status, "slot": slot}
	if reason != "" {
		m["reason"] = reason
	}
	body, _ = json.Marshal(m)
	return "heartbeat#" + route + "#" + strconv.FormatInt(slot, 10), body
}

// beat sends a beat to every route that has a place to hand over to, and keeps how each came out. status and reason say whether the way is well.
func (s *Service) beat(ctx context.Context, status, reason string) {
	if s.routes == nil || s.sender == nil {
		return
	}
	at := s.clock.Now().UTC()
	for _, route := range s.routes.Names() {
		key, body := beatBody(route, at, s.beatEvery, status, reason)
		sctx, cancel := context.WithTimeout(ctx, sendTimeout)
		serr := s.sender.Send(sctx, Message{Route: route, Key: key, Event: EventHeartbeat, Body: body, Attempt: 1})
		cancel()
		code := ""
		if serr != nil {
			code = serr.Code
		}
		if err := s.st.RecordBeat(ctx, route, at, serr == nil, code); err != nil {
			s.log.Warn("a heartbeat could not be recorded", "route", route, "error", err.Error())
		}
	}
	s.lastBeat = at
}
