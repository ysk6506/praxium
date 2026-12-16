package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The rounds of the retention of the history that the server makes (ADR-0240). The tests start with hrt.

// hrtStore is a store of three KGs whose rounds are scripted: what each call of a KG gives, in order.
type hrtStore struct {
	kgs    []graph.KG
	rounds map[string][]hrtRound
	calls  map[string]int
}

type hrtRound struct {
	res pgstore.PruneResult
	err error
}

func (s *hrtStore) ListKGs(context.Context) ([]graph.KG, error) { return s.kgs, nil }

func (s *hrtStore) PruneHistory(_ context.Context, kg graph.KGID, _ pgstore.PrunePolicy, _ time.Time) (pgstore.PruneResult, error) {
	k := kg.String()
	r := s.rounds[k][s.calls[k]]
	s.calls[k]++
	return r.res, r.err
}

func hrtKG(t *testing.T, id string) graph.KG {
	t.Helper()
	k, err := kernel.ParseID[graph.KGKind](id)
	if err != nil {
		t.Fatal(err)
	}
	return graph.KG{ID: k, Name: id}
}

// [REQ-1469]
// A KG whose rounds delete rows is one line of the log and one of the audit record, written by the system, whatever the number of rounds it took; a KG that
// has nothing to delete is none; a round that fails after it had deleted something is a line that says it is partial, and the next KG is still made.
func TestHrtTheSweepTellsWhatItDidToEachKGOnceInTheLogAndInTheRecord(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 6, 1, 3, 0, 0, 0, time.UTC))
	audit := access.NewMemoryAuditLog(0, clock.Now)
	a, b, c := hrtKG(t, "kg-a"), hrtKG(t, "kg-b"), hrtKG(t, "kg-c")
	store := &hrtStore{kgs: []graph.KG{c, b, a}, calls: map[string]int{}, rounds: map[string][]hrtRound{
		"kg-a": {{res: pgstore.PruneResult{History: 40, Light: 70, Raised: true, More: true, Removed: map[string]int64{"object_hist": 5}}},
			{res: pgstore.PruneResult{History: 40, Light: 70, Removed: map[string]int64{"object_hist": 2, "change_entry": 3}}}},
		"kg-b": {{res: pgstore.PruneResult{Removed: map[string]int64{}}}},
		"kg-c": {{res: pgstore.PruneResult{History: 9, Removed: map[string]int64{"light_change": 4}}, err: errors.New("the database refused")}},
	}}
	var logs bytes.Buffer
	j := historyFor(store, historyOptions{days: 365, lightDays: 7}, audit, clock, slog.New(slog.NewTextHandler(&logs, nil)))
	if j == nil {
		t.Fatal("no jobs for a store that deletes history")
	}
	j.sweep(context.Background())
	lines := gaLines(t, audit, access.ActionHistoryPruned)
	if len(lines) != 2 {
		t.Fatalf("the lines of the record: %+v", lines)
	}
	byKG := map[string]access.AuditEntry{}
	for _, l := range lines {
		byKG[l.TargetID] = l
	}
	if l := byKG["kg-a"]; l.Actor != "(system)" || l.TargetKind != "kg" || l.Detail["removed_total"] != int64(10) || l.Detail["history_floor"] != int64(40) || l.Detail["partial"] != nil {
		t.Errorf("the line of the KG that was cleaned: %+v", l)
	}
	if l := byKG["kg-c"]; l.Detail["partial"] != true || l.Detail["removed_total"] != int64(4) {
		t.Errorf("the line of the KG whose round failed: %+v", l)
	}
	if store.calls["kg-a"] != 2 || store.calls["kg-b"] != 1 || store.calls["kg-c"] != 1 {
		t.Errorf("the rounds: %v", store.calls)
	}
	text := logs.String()
	if strings.Count(text, "history_pruned") != 2 || !strings.Contains(text, "kg=kg-a") || !strings.Contains(text, "the database refused") || strings.Contains(text, "kg=kg-b") {
		t.Errorf("the log:\n%s", text)
	}
}

// [REQ-1461]
// The flags are the ones the guide gives, a negative number is refused, 0 keeps for ever and a server that keeps everything makes no rounds, and the start says how
// long the history is kept.
func TestHrtTheFlagsOfTheRetentionAreCheckedAndTheStartSaysThem(t *testing.T) {
	o, err := parseServe(nil)
	if err != nil {
		t.Fatal(err)
	}
	if o.history.days != 365 || o.history.lightDays != 7 || checkHistoryFlags(o.history) != nil {
		t.Fatalf("the defaults: %+v", o.history)
	}
	pol := o.history.policy()
	if pol.History != 365*24*time.Hour || pol.Light != 7*24*time.Hour {
		t.Errorf("the policy: %+v", pol)
	}
	for _, args := range [][]string{{"-history-retention-days", "-1"}, {"-light-change-retention-days", "-2"}} {
		bad, err := parseServe(args)
		if err != nil {
			t.Fatal(err)
		}
		if checkHistoryFlags(bad.history) == nil {
			t.Errorf("%v is refused", args)
		}
	}
	forever, err := parseServe([]string{"-history-retention-days", "0", "-light-change-retention-days", "0"})
	if err != nil || checkHistoryFlags(forever.history) != nil || !forever.history.off() {
		t.Fatalf("0 keeps for ever: %+v %v", forever.history, err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 6, 1, 3, 0, 0, 0, time.UTC))
	store := &hrtStore{calls: map[string]int{}}
	if historyFor(store, forever.history, nil, clock, slog.Default()) != nil {
		t.Error("a server that keeps everything makes rounds")
	}
	if historyFor(struct{}{}, o.history, nil, clock, slog.Default()) != nil {
		t.Error("a store that has no history to delete makes rounds")
	}
	var logs bytes.Buffer
	stop := startHistoryKeep(context.Background(), historyFor(store, o.history, nil, clock, slog.Default()), o.history, slog.New(slog.NewTextHandler(&logs, nil)))
	stop()
	if text := logs.String(); !strings.Contains(text, "history_retention_days=365") || !strings.Contains(text, "light_change_retention_days=7") || !strings.Contains(text, "deleting=true") {
		t.Errorf("the start says: %s", text)
	}
}
