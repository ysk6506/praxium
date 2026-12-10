package main

import (
	"context"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// What the objectives and the rules of the alerts are about is checked with the set (ADR-0219): the definitions of the set have to make it. The names are made up.

// monStore merges a change of a source that makes the physical servers, the objectives and the rules, the way a merged change does, as test setup.
func monStore(t *testing.T, q *queryDefs, withMapping bool, objectives, rules map[string]string) error {
	t.Helper()
	st, unlock, err := q.desk.lockedState()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	var changes []definitions.Change
	if withMapping {
		changes = append(changes,
			definitions.Change{Kind: ingest.ItemKindSource, Name: "src_a", SchemaVersion: ingest.ItemSchemaVersion, Body: []byte(impSource("src_a", "ds_a"))},
			definitions.Change{Kind: ingest.ItemKindMapping, Name: "src_a", SchemaVersion: ingest.ItemSchemaVersion, Body: []byte(impMapping("src_a", impFeed("f_a", "ds_a")))})
	}
	for name, body := range objectives {
		changes = append(changes, definitions.Change{ItemID: definitions.ObjectiveItemPrefix + name, Kind: definitions.KindObjective, Name: name, SchemaVersion: 1, Body: []byte(body)})
	}
	for name, body := range rules {
		changes = append(changes, definitions.Change{ItemID: definitions.AlertRuleItemPrefix + name, Kind: definitions.KindAlertRule, Name: name, SchemaVersion: 1, Body: []byte(body)})
	}
	_, err = proposeOnce(context.Background(), st, q.desk.d.clock, oneShot{command: "test monitors", origin: definitions.OriginChange, actor: definitions.Actor{ID: "ada"},
		message: "monitors", changes: changes, check: setCheck{st: st}})
	return err
}

const (
	monAbout = `{"id":"%s","target":{"kind":"object_type","id":"%s"},"kind":"fill_rate","threshold":{"min":0.9},"severity":"warning"}`
	monRule  = `{"id":"missed","kind":"objective_missed","match":{"objective":"%s"},"route":"default"}`
)

// [REQ-1283] [ADR-0219] a change that merges an objective about an object type that no mapping of the set makes is refused with the objective named, and one that
// comes together with the mapping that makes it is merged; a rule about an objective that the set does not have is refused, and one about an objective of the
// set is merged.
func TestTheSetMustHaveWhatAnObjectiveAndARuleAreAbout(t *testing.T) {
	q, _ := obFolder(t)
	about := func(id, typ string) string {
		return strings.Replace(strings.Replace(monAbout, "%s", id, 1), "%s", typ, 1)
	}
	rule := func(objective string) string { return strings.Replace(monRule, "%s", objective, 1) }
	// the mapping makes the physical servers, and the objective is about the racks
	err := monStore(t, q, true, map[string]string{"racks-named": about("racks-named", "Rack")}, nil)
	if err == nil || !strings.Contains(err.Error(), "racks-named") || !strings.Contains(err.Error(), "type Rack") {
		t.Fatalf("an objective about a type no mapping makes was merged: %v", err)
	}
	// an objective about no definition at all
	if err := monStore(t, q, false, map[string]string{"servers-named": about("servers-named", "PhysicalServer")}, nil); err == nil {
		t.Fatal("an objective was merged with no mapping behind it")
	}
	// together with the mapping that makes the type
	if err := monStore(t, q, true, map[string]string{"servers-named": about("servers-named", "PhysicalServer")}, nil); err != nil {
		t.Fatalf("an objective together with its mapping: %v", err)
	}
	// a rule about an objective the set does not have
	if err := monStore(t, q, false, nil, map[string]string{"missed": rule("no-such")}); err == nil || !strings.Contains(err.Error(), "objective no-such") {
		t.Fatalf("a rule about an objective the set does not have: %v", err)
	}
	if err := monStore(t, q, false, nil, map[string]string{"missed": rule("servers-named")}); err != nil {
		t.Fatalf("a rule about an objective of the set: %v", err)
	}
}

// [REQ-1283] [ADR-0219] what a change of a source or a mapping reaches tells the objectives and the rules that are about what it makes (not counted towards the
// wide reach), and those the removal of the item would leave about nothing.
func TestTheReachOfAChangeTellsTheObjectivesAndTheRules(t *testing.T) {
	q, _ := obFolder(t)
	ctx := context.Background()
	obj := strings.Replace(strings.Replace(monAbout, "%s", "servers-named", 1), "%s", "PhysicalServer", 1)
	if err := monStore(t, q, true, map[string]string{"servers-named": obj}, map[string]string{"missed": strings.Replace(monRule, "%s", "servers-named", 1)}); err != nil {
		t.Fatal(err)
	}
	st, head, err := q.desk.head(ctx)
	if err != nil || st == nil {
		t.Fatal(st, err)
	}
	byID := map[string]definitions.ResolvedItem{}
	mapping := ""
	for _, it := range head {
		byID[it.ItemID] = it
		if it.Kind == ingest.ItemKindMapping {
			mapping = it.ItemID
		}
	}
	reach := lineageReach(ctx, st, head, byID)(mapping)
	want := []string{"al.missed", "ob.servers-named"}
	if strings.Join(reach.Monitors, ",") != strings.Join(want, ",") || strings.Join(reach.Breaking, ",") != strings.Join(want, ",") {
		t.Fatalf("the monitors %v and those that break %v, want %v", reach.Monitors, reach.Breaking, want)
	}
	for _, d := range reach.Dependents {
		if strings.HasPrefix(d, "ob.") || strings.HasPrefix(d, "al.") {
			t.Errorf("a monitor is counted towards the wide reach: %v", reach.Dependents)
		}
	}
}
