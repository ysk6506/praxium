// Package events is the stream of events of the server (ADR-0184, rest-api.md 3-10, agent-integration.md 4): what happened that a screen or an
// always-on agent waits for, as notices and never as values. It holds the closed list of the kinds of events with the fields each may carry
// (REQ-535, REQ-203), the log that keeps them for a time with the order they were committed in (REQ-536), and the ids of events, which say
// where in the log a reader is and nothing else.
//
// An event is appended once the thing it tells of has happened, under one lock that gives it its place, so a reader that goes on after an id
// never misses an event that was committed later with a number it had taken before. The log is in the memory of one server: a server that
// starts again has no events of the one before, and an id of it is refused as too old. The unit knows no network, no account and no database.
package events
