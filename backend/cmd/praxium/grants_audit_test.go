package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/identity"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The wiring of the grants and of the audit record in the program (ADR-0194): the use of a secret is a line of the record before the value is given out, the
// holds and the switches outlive a restart, the retention and the sweep of the age of secrets write what they do, and the flags are checked. Helpers start with ga.

// gaAudit makes the audit record the tests read, on the clock of the rig.
func gaAudit(clock kernel.Clock) *access.MemoryAuditLog {
	return access.NewMemoryAuditLog(0, clock.Now)
}

func gaLines(t *testing.T, a access.AuditLog, action string) []access.AuditEntry {
	t.Helper()
	out, err := a.Query(context.Background(), access.AuditQuery{Action: action})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// [REQ-212] [REQ-497]
// Each use of a secret is a line of the audit record: who, which secret, which source, which address and for what; a refused use is a line too; no line
// holds the value.
func TestGaTheUseOfASecretIsALineOfTheRecord(t *testing.T) {
	e := sopsNew(t)
	e.kit.audit = gaAudit(e.e.w.clock)
	e.putToken(t, []string{"src_a"})
	ctx := context.Background()
	if _, err := e.ops.Check(ctx, httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada"}); err != nil {
		t.Fatal(err)
	}
	lines := gaLines(t, e.kit.audit, access.ActionSecretOpened)
	if len(lines) != 1 {
		t.Fatalf("one use, one line: %+v", lines)
	}
	l := lines[0]
	if l.Actor != "ada" || l.TargetKind != "secret" || l.TargetID != "tok_a" || l.Outcome != access.OutcomeAllowed || l.Detail["source_id"] != "src_a" ||
		l.Detail["host"] != "127.0.0.1" || l.Detail["purpose"] != "check" || l.Detail["version"] != 1 {
		t.Fatalf("the line of a use: %+v", l)
	}
	noValue(t, "the record", fmt.Sprintf("%+v", lines))
}

// [REQ-212]
// A secret that the source may not use is refused, and the refusal is a line of the record with its code.
func TestGaARefusedUseOfASecretIsALineToo(t *testing.T) {
	e := sopsNew(t)
	e.kit.audit = gaAudit(e.e.w.clock)
	e.putToken(t, []string{"src_other"})
	if _, err := e.ops.Check(context.Background(), httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada"}); err != nil {
		t.Fatal(err)
	}
	lines := gaLines(t, e.kit.audit, access.ActionSecretOpened)
	if len(lines) != 1 || lines[0].Outcome != access.OutcomeRefused || lines[0].Detail["code"] != string(secrets.CodeScopeDenied) {
		t.Fatalf("the refused use: %+v", lines)
	}
}

type gaBrokenAudit struct{ access.AuditLog }

func (gaBrokenAudit) Append(context.Context, access.AuditEntry) error {
	return errors.New("the table is down")
}

// [REQ-212]
// A use that cannot be written to the record is not given out: the value is closed and the source is not reached with it.
func TestGaAUseThatCannotBeRecordedIsNotGivenOut(t *testing.T) {
	e := sopsNew(t)
	e.kit.audit = gaBrokenAudit{gaAudit(e.e.w.clock)}
	e.putToken(t, []string{"src_a"})
	res, err := e.ops.Check(context.Background(), httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada"})
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Datasets[0].Result; r.Kind == ingest.CheckOK {
		t.Errorf("the check went on without a record: %+v", r)
	}
	if got := e.api.srkTokens(); len(got) != 0 {
		t.Errorf("the source was reached by a value that was not recorded: %v", got)
	}
}

// [REQ-210] [REQ-212]
// The value of a secret is in no answer of any path: the check, the introspection, the list and the read of the secrets, the hold of the sources, the log and
// the audit record.
func TestGaTheValueOfASecretIsNowhereButTheStore(t *testing.T) {
	e := sopsNew(t)
	audit := gaAudit(e.e.w.clock)
	e.kit.audit = audit
	e.putToken(t, []string{"src_a"})
	ctx := context.Background()
	var seen []string
	add := func(what string, v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		raw, _ := json.Marshal(v)
		seen = append(seen, what+": "+string(raw))
	}
	chk, err := e.ops.Check(ctx, httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada"})
	add("check", chk, err)
	in, err := e.ops.Introspect(ctx, httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada", MaxRows: 1})
	add("introspect", in, err)
	list, err := e.desk.List(ctx)
	add("list", list, err)
	one, err := e.desk.Get(ctx, "tok_a")
	add("get", one, err)
	refs, err := e.desk.Referrers(ctx, "tok_a")
	add("referrers", refs, err)
	holds := newHoldBook(identity.NewMemoryStore(), e.e.w.clock)
	if err := holds.Hold(ctx, access.Subject{ID: "ops"}, "tok_a", refs, "leaked"); err != nil {
		t.Fatal(err)
	}
	held, err := holds.HeldBy(ctx, "tok_a")
	add("held", held, err)
	lines, err := audit.Query(ctx, access.AuditQuery{})
	add("record", lines, err)
	seen = append(seen, "log: "+e.logs.String())
	for _, text := range seen {
		noValue(t, strings.SplitN(text, ":", 2)[0], text)
	}
	if len(lines) == 0 {
		t.Fatal("the use was recorded, and that record is among what was searched")
	}
}

// [REQ-217]
// The hold of the sources of a secret is kept in the store: another server over the same store, or the same one after a restart, sees it; a source of
// another secret stays held when one is let go; letting go says which sources were held.
func TestGaTheHoldOfSourcesOutlivesARestart(t *testing.T) {
	store := identity.NewMemoryStore()
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	ctx := context.Background()
	ops := access.Subject{ID: "ops", Roles: []access.Role{access.RoleOperator}}
	a := newHoldBook(store, clock)
	if err := a.Hold(ctx, ops, "s1", []string{"src_a", "src_b"}, "leaked"); err != nil {
		t.Fatal(err)
	}
	if err := a.Hold(ctx, ops, "s2", []string{"src_b", "src_c"}, "leaked"); err != nil {
		t.Fatal(err)
	}
	b := newHoldBook(store, clock) // a restart
	for src, want := range map[string]bool{"src_a": true, "src_b": true, "src_c": true, "src_d": false} {
		if got := b.Held(src); got != want {
			t.Errorf("%s held = %v", src, got)
		}
	}
	freed, err := b.Release(ctx, ops, "s1")
	if err != nil || strings.Join(freed, ",") != "src_a,src_b" {
		t.Fatalf("freed: %v %v", freed, err)
	}
	if b.Held("src_a") || !b.Held("src_b") || !b.Held("src_c") {
		t.Error("src_b stays held by the other secret; src_a is free")
	}
	if freed, _ = b.Release(ctx, ops, "s1"); len(freed) != 0 {
		t.Errorf("a second release frees nothing: %v", freed)
	}
	// another server sees a change within the refresh
	if err := a.Hold(ctx, ops, "s3", []string{"src_d"}, "x"); err != nil {
		t.Fatal(err)
	}
	if b.Held("src_d") {
		t.Log("seen at once")
	}
	clock.Advance(holdRefresh + time.Second)
	if !b.Held("src_d") {
		t.Error("a hold made by another server is seen after the refresh")
	}
}

type gaFailingStore struct{ identity.Store }

func (gaFailingStore) Scan(context.Context, string, func(string, []byte, int64) error) error {
	return errors.New("store down")
}

// [REQ-217]
// A source whose hold cannot be read is held: nothing is let through on a guess.
func TestGaASourceIsHeldWhenTheHoldsCannotBeRead(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	if !newHoldBook(gaFailingStore{identity.NewMemoryStore()}, clock).Held("src_a") {
		t.Error("held")
	}
}

// [REQ-586]
// A query that is turned off stays off after a restart, and turning it on again is kept; turning one off ends the calls of it that run now.
func TestGaASwitchOfAQueryOutlivesARestart(t *testing.T) {
	store := identity.NewMemoryStore()
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	ctx := context.Background()
	ops := access.Subject{ID: "ops"}
	sw := queryexec.NewSwitches()
	book, err := newSwitchBook(ctx, sw, store, clock)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("0f", 32)
	if _, ended, err := book.Off(ctx, ops, httpapi.SwitchSavedQuery, "q1", "slow"); err != nil || ended != 0 {
		t.Fatalf("off: %d %v", ended, err)
	}
	if _, _, err := book.Off(ctx, ops, httpapi.SwitchStatement, hash, "slow"); err != nil {
		t.Fatal(err)
	}
	if !sw.Killed("q1", "") || !sw.Killed("", hash) {
		t.Fatal("the executor refuses them")
	}
	// the same query turned off again changes nothing
	if again, _, _ := book.Off(ctx, access.Subject{ID: "other"}, httpapi.SwitchSavedQuery, "q1", "again"); again.By != "ops" {
		t.Errorf("the first switch stays: %+v", again)
	}
	// a restart: a new executor list over the same store
	sw2 := queryexec.NewSwitches()
	book2, err := newSwitchBook(ctx, sw2, store, clock)
	if err != nil {
		t.Fatal(err)
	}
	if !sw2.Killed("q1", "") || !sw2.Killed("", hash) {
		t.Fatal("a restart does not turn a query on")
	}
	list, err := book2.List(ctx)
	if err != nil || len(list) != 2 || list[0].ID != "saved_q1" || list[1].ID != "statement_"+hash {
		t.Fatalf("list: %+v %v", list, err)
	}
	if _, err := book2.On(ctx, ops, "saved_q1"); err != nil || sw2.Killed("q1", "") {
		t.Fatalf("on: %v", err)
	}
	var missing *httpapi.QuerySwitchMissing
	if _, err := book2.On(ctx, ops, "saved_q1"); !errors.As(err, &missing) {
		t.Fatalf("a switch that is not there: %v", err)
	}
	sw3 := queryexec.NewSwitches()
	if _, err := newSwitchBook(ctx, sw3, store, clock); err != nil || sw3.Killed("q1", "") || !sw3.Killed("", hash) {
		t.Fatalf("the restore outlives a restart too: %v", err)
	}
}

type gaSecrets struct {
	httpapi.SecretAdmin
	list []httpapi.SecretInfo
}

func (s gaSecrets) List(context.Context) ([]httpapi.SecretInfo, error) { return s.list, nil }

// [REQ-213] [REQ-586]
// The daily job deletes the lines past the retention and writes that it did; it writes one line for each secret that is due soon or overdue, once a day for
// each state, with no value.
func TestGaTheDailyJobsPurgeAndRemindOfRotation(t *testing.T) {
	start := time.Date(2030, 6, 1, 3, 0, 0, 0, time.UTC)
	clock := kernel.NewManualClock(start)
	audit := access.NewMemoryAuditLog(0, clock.Now)
	ctx := context.Background()
	for _, age := range []int{400, 10} {
		if err := audit.Append(ctx, access.AuditEntry{At: start.AddDate(0, 0, -age), Actor: "ada", Action: "x", Outcome: access.OutcomeOK}); err != nil {
			t.Fatal(err)
		}
	}
	made := func(daysAgo int) []httpapi.SecretVersion {
		return []httpapi.SecretVersion{{Version: 1, CreatedAt: start.AddDate(0, 0, -daysAgo)}}
	}
	list := []httpapi.SecretInfo{
		{ID: "fresh", Version: 1, Versions: made(5)}, {ID: "soon", Version: 1, Versions: made(80)}, {ID: "late", Version: 1, Versions: made(120)},
		{ID: "none", Versions: nil},
	}
	j := &auditJobs{audit: audit, opts: auditOptions{retentionDays: 365, rotationDays: 90}, clock: clock, log: slog.New(slog.NewTextHandler(io.Discard, nil)), secrets: gaSecrets{list: list}}
	j.runOnce(ctx)
	if purged := gaLines(t, audit, access.ActionAuditPurged); len(purged) != 1 || purged[0].Detail["deleted"] != int64(1) || purged[0].Actor != "(system)" {
		t.Fatalf("the purge is a line: %+v", purged)
	}
	if old := gaLines(t, audit, "x"); len(old) != 1 {
		t.Fatalf("the line past the retention is gone and the other stays: %+v", old)
	}
	due := gaLines(t, audit, access.ActionSecretRotationDue)
	states := map[string]string{}
	for _, l := range due {
		states[l.TargetID], _ = l.Detail["state"].(string)
	}
	if len(due) != 2 || states["soon"] != "due_soon" || states["late"] != "overdue" {
		t.Fatalf("the reminders: %+v", due)
	}
	j.runOnce(ctx)
	if again := gaLines(t, audit, access.ActionSecretRotationDue); len(again) != 2 {
		t.Fatalf("one line a day for each state: %d", len(again))
	}
	clock.Advance(24 * time.Hour)
	j.runOnce(ctx)
	if next := gaLines(t, audit, access.ActionSecretRotationDue); len(next) != 4 {
		t.Fatalf("a new day reminds again: %d", len(next))
	}
}

// [REQ-586]
// With no retention nothing is deleted, and a record that cannot purge (it is not a purger) is left alone.
func TestGaWithoutARetentionNothingIsDeleted(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 6, 1, 3, 0, 0, 0, time.UTC))
	audit := access.NewMemoryAuditLog(0, clock.Now)
	_ = audit.Append(context.Background(), access.AuditEntry{At: clock.Now().AddDate(-5, 0, 0), Actor: "ada", Action: "x", Outcome: access.OutcomeOK})
	j := &auditJobs{audit: audit, opts: auditOptions{}, clock: clock, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	j.runOnce(context.Background())
	if got := gaLines(t, audit, "x"); len(got) != 1 {
		t.Fatalf("kept: %+v", got)
	}
}

// [REQ-502] [REQ-213]
// The flags: the defaults are the ones the guide gives, a negative number and a grade that is none are refused, and the cap of the MCP interface is open
// unless it is raised.
func TestGaTheAuditFlagsAreChecked(t *testing.T) {
	o, err := parseServe(nil)
	if err != nil {
		t.Fatal(err)
	}
	if o.audit.retentionDays != 1095 || o.audit.rotationDays != 90 || o.mcp.grantCap() != access.GradeOpen {
		t.Fatalf("defaults: %+v %v", o.audit, o.mcp.grantCap())
	}
	if err := checkAuditFlags(o); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-audit-retention-days", "-1"}, {"-secret-rotation-days", "-3"}, {"-mcp-max-sensitivity", "secret"}} {
		bad, err := parseServe(args)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkAuditFlags(bad); err == nil {
			t.Errorf("%v is refused", args)
		}
	}
	raised, _ := parseServe([]string{"-mcp-max-sensitivity", "Restricted"})
	if raised.mcp.grantCap() != access.GradeRestricted || checkAuditFlags(raised) != nil {
		t.Errorf("raised: %v", raised.mcp.grantCap())
	}
}

// gaPurger is an audit record whose retention deletes a bounded number of lines per call: it says what each call deleted, and whether it stopped at its limit.
type gaPurger struct {
	*access.MemoryAuditLog
	calls []int64
	fail  map[int]error
}

func (p *gaPurger) Purge(_ context.Context, _ time.Time) (int64, error) {
	i := 0
	for ; i < len(p.calls); i++ {
		if p.calls[i] >= 0 {
			break
		}
	}
	n := p.calls[i]
	p.calls[i] = -1
	return n, p.fail[i]
}

func (p *gaPurger) PurgeLeft(n int64) bool { return n >= 100 }

// [REQ-586]
// The retention goes on while a call says that it stopped at its limit, and writes a line for each call that deleted lines; a call that fails after
// deleting some is a line marked partial, and the rest is left for the next day (ADR-0209).
func TestGaTheRetentionGoesOnWhileACallStoppedAtItsLimit(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 6, 1, 3, 0, 0, 0, time.UTC))
	ctx := context.Background()
	p := &gaPurger{MemoryAuditLog: gaAudit(clock), calls: []int64{100, 100, 7, 55}}
	j := &auditJobs{audit: p, opts: auditOptions{retentionDays: 365}, clock: clock, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	j.purge(ctx)
	lines := gaLines(t, p, access.ActionAuditPurged)
	if len(lines) != 3 || p.calls[3] != 55 {
		t.Fatalf("three calls (100, 100, 7) and no fourth: %d lines, calls left %v", len(lines), p.calls)
	}
	p = &gaPurger{MemoryAuditLog: gaAudit(clock), calls: []int64{100, 40, 50}, fail: map[int]error{1: errors.New("the writer was busy")}}
	j.audit = p
	j.purge(ctx)
	lines = gaLines(t, p, access.ActionAuditPurged)
	if len(lines) != 2 || p.calls[2] != 50 {
		t.Fatalf("the failed call stops the job: %d lines, calls left %v", len(lines), p.calls)
	}
	var partial int
	for _, l := range lines {
		if l.Detail["partial"] == true {
			partial++
			if l.Detail["deleted"] != int64(40) {
				t.Errorf("the partial line says what was deleted: %+v", l.Detail)
			}
		}
	}
	if partial != 1 {
		t.Errorf("one line is partial: %+v", lines)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	p = &gaPurger{MemoryAuditLog: gaAudit(clock), calls: []int64{100, 100}}
	j.audit = p
	j.purge(cctx)
	if p.calls[0] != 100 {
		t.Errorf("a context that has ended starts nothing: %v", p.calls)
	}
}

// [REQ-586] [REQ-186]
// A built-in read is in the log only: its durable line is the one of its route (ADR-0209). What the database refused of it is kept as a line of its own
// kind, and a free-form statement and a saved query are lines as before.
func TestGaABuiltinReadWritesNoDurableLineOfTheStatement(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 6, 1, 3, 0, 0, 0, time.UTC))
	audit := gaAudit(clock)
	a := queryAudit{slogAudit: slogAudit{slog.New(slog.NewTextHandler(io.Discard, nil))}, audit: audit, clock: clock}
	ctx := context.Background()
	for _, e := range []queryexec.Event{
		{Account: "ada", Path: queryexec.PathBuiltin, SQLHash: "h1", Outcome: queryexec.OutcomeOK},
		{Account: "ada", Path: queryexec.PathBuiltin, SQLHash: "h1", Outcome: queryexec.OutcomeBusy},
		{Account: "ada", Path: queryexec.PathBuiltin, SQLHash: "h2", Outcome: queryexec.OutcomeDenied},
		{Account: "ada", Path: queryexec.PathAdHoc, SQLHash: "h3", Outcome: queryexec.OutcomeOK},
		{Account: "ada", Path: queryexec.PathSaved, SavedID: "rack-power", SQLHash: "h4", Outcome: queryexec.OutcomeOK},
	} {
		a.Record(ctx, e)
	}
	got := map[string]string{}
	lines := gaLines(t, audit, access.ActionQueryAudit)
	for _, l := range lines {
		got[l.TargetKind+"/"+l.TargetID] = l.Outcome
	}
	if len(lines) != 3 || got["builtin_read/h2"] != access.OutcomeDenied || got["statement/h3"] != access.OutcomeOK || got["saved_query/rack-power"] != access.OutcomeOK {
		t.Errorf("the lines of the record: %+v", got)
	}
}
