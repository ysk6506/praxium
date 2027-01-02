package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// An object that closes because its records went apart, with no record set taking its keys, is told as split into the objects its records are in now (ADR-0266
// decision 10): a key two things claim is nobody's, so no line of the index says where the old id went.

// splSplitsOf are the ids that the history says were split off an object, sorted.
func (s *splServer) splSplitsOf(t *testing.T, from string) []string {
	t.Helper()
	var out []string
	for _, e := range s.splEvents(t) {
		if e.kind == "split" && e.into == from {
			out = append(out, e.retired)
		}
	}
	slices.Sort(out)
	return out
}

// upbIDs are the ids of the named live servers, sorted.
func upbIDs(t *testing.T, s *splServer, names ...string) []string {
	t.Helper()
	all := s.splServers(t)
	var out []string
	for _, name := range names {
		if all[name] == "" {
			t.Fatalf("no server %s: %v", name, all)
		}
		out = append(out, all[name])
	}
	slices.Sort(out)
	return out
}

// [REQ-2046] [REQ-2063]
// beta.3 kept b-2 and b-4 as one object by their system uuid, and they give two serial numbers: b-4 is the server a-2 and b-2 one of its own. The upgrade closes the
// object, says that the two were split off it and counts them.
func TestUpbTheUpgradeTellsAnObjectWhoseRecordsWentApartAsSplit(t *testing.T) {
	s := upbRig(t)
	upbBeta3(t, s, nil)
	before := upbNames(t, s.dsn)
	old := before["b-2"] + before["b-4"]
	upbUpgrade(t, s)
	want := upbIDs(t, s, "a-2", "b-2")
	if got := s.splSplitsOf(t, old); !slices.Equal(got, want) {
		t.Errorf("split off %s: %v, want %v; the history: %v", old, got, want, s.splEvents(t))
	}
	if got := upbText(t, s, `SELECT jsonb_path_query_first(jsonb_agg(counts), '$[*].**.upgrade ? (@.merged >= 0)')::text FROM sync_run`); got != `{"split": 2, "merged": 2, "children": 1}` {
		t.Errorf("the summary of the upgrade: %s", got)
	}
}

// [REQ-2046]
// Two records of one system uuid are one server of a feed that retires objects. Then each gives a serial number of its own: the uuid is nobody's, the two are two new servers, and the history says
// that both were split off the one there was.
func TestSplAnObjectWhoseRecordsWentApartByADisputedKeyIsToldAsSplit(t *testing.T) {
	s := splStart(t, func(b *splAPI) (string, string) {
		return fmt.Sprintf(upbSourceB, "http://"+b.hostPort()+"/v1"), impMapping("src_b", strings.Replace(fmt.Sprintf(upbFeedB, upbSerialKey), `"creates_objects":true`, `"creates_objects":true,"retires_objects":true`, 1))
	})
	s.b.set("/servers", upbServerB("x", "uuid-9", "192.0.2.90", ""), upbServerB("y", "uuid-9", "192.0.2.91", ""))
	s.splRun(t, "src_b")
	one := s.splServers(t)
	old := one["x"] + one["y"]
	if len(one) != 1 || old == "" {
		t.Fatalf("one server at first: %v", one)
	}
	s.b.set("/servers", upbServerB("x", "uuid-9", "192.0.2.90", "SN-8"), upbServerB("y", "uuid-9", "192.0.2.91", "SN-9"))
	s.splRun(t, "src_b")
	want := upbIDs(t, s, "x", "y")
	if got := upbText(t, s, `SELECT (retired_seq IS NOT NULL)::text FROM s_1.object WHERE ref = '`+old+`'`); got != "true" {
		t.Errorf("the object there was is closed: %s", got)
	}
	if got := s.splSplitsOf(t, old); !slices.Equal(got, want) {
		t.Errorf("split off %s: %v, want %v; the history: %v", old, got, want, s.splEvents(t))
	}
}
