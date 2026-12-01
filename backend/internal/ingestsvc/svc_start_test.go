package ingestsvc_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-712] [REQ-713]
// A run is started for a source of a KG, driven to its end in the background and read as its record says it, with the report of the
// runner; a second start of the source while the run is not over is refused with the run that is there. What cannot start (no source in
// the definitions, a reader that cannot be made, a KG other than main that is not there, a word that is not a safeguard, definitions that
// do not open) is refused before any run is opened.
func TestSvcARunIsStartedDrivenToItsEndAndRead(t *testing.T) {
	e := svcOpen(t)
	rd := e.svcDefine()
	gate := rd.svcHold()
	s, _ := e.svcService("srv-a", nil)
	no, err := s.Start(e.ctx, "svc", "src_inv", []string{"mass_loss", "first_apply", "mass_loss"})
	if err != nil {
		t.Fatal(err)
	}
	<-rd.entered
	_, err = s.Start(e.ctx, e.kg.ID.String(), "src_inv", nil)
	if had, ok := ingestsvc.ExistingRun(err); !ok || had != no || !svcCodeIs(err, ingest.CodeRunOpen) {
		t.Fatalf("a second start of the source: %v (%d)", err, had)
	}
	close(gate)
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	run, err := s.Get(e.ctx, no)
	if err != nil {
		t.Fatal(err)
	}
	if run.ID != no || run.KG != e.kg.ID.String() || run.Source != "src_inv" || run.Stage != string(ingest.RunSucceeded) || run.EndedAt.IsZero() ||
		!slices.Equal(run.Accept, []string{"first_apply", "mass_loss"}) || run.End.Code != "" || len(run.Report.Datasets) != 3 || run.Report.Identify.NewObjects == 0 {
		t.Fatalf("the run as read: %+v", run)
	}
	if e.svcHead(e.kg.ID).Rows == 0 {
		t.Error("the run left the KG empty")
	}
	for _, c := range []struct {
		name, kg, source string
		accept           []string
		code             kernel.Code
	}{
		{"no source", "svc", "src_none", nil, kernel.CodeNotFound},
		{"no KG", "kg-other", "src_inv", nil, graph.CodeKGNotFound},
		{"no KG named", "", "src_inv", nil, kernel.CodeInvalidValue},
		{"a bad word", "svc", "src_inv", []string{"Mass Loss"}, kernel.CodeInvalidValue},
		{"a reason the safeguards do not give", "svc", "src_inv", []string{"not_a_reason"}, kernel.CodeInvalidValue},
		{"too many", "svc", "src_inv", make([]string, ingestsvc.MaxAccept+1), kernel.CodeInvalidValue},
	} {
		if _, err := s.Start(e.ctx, c.kg, c.source, c.accept); !svcCodeIs(err, c.code) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	e.src.mu.Lock()
	e.src.beginErr = svcClassed{class: ingest.EndConfig}
	e.src.mu.Unlock()
	if _, err := s.Start(e.ctx, "svc", "src_inv", nil); err == nil || ingestsvc.ClassOf(err) != ingest.EndConfig {
		t.Errorf("definitions that do not open: %v", err)
	}
	if n := e.svcInt(`SELECT count(*) FROM sync_run`); n != 1 {
		t.Errorf("%d runs were opened, not 1", n)
	}
}

// [REQ-712]
// A start for the KG main makes it when there is none, of the model of the definitions; a run of a source a server cannot read is refused
// with the reader's error before anything is made.
func TestSvcAStartForMainMakesItWhenThereIsNone(t *testing.T) {
	e := svcOpenEmpty(t)
	e.svcDefineSmall("src_s")
	s, _ := e.svcService("srv-a", nil)
	no, err := s.Start(e.ctx, graph.MainAlias, "src_s", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	kg, err := e.kgs.GetKG(e.ctx, graph.MainAlias)
	if err != nil || kg.Name != graph.MainAlias || kg.Role != graph.RoleProduction || kg.DefinitionSetHash != e.reg.Hash() {
		t.Fatalf("the KG main: %+v %v", kg, err)
	}
	if again, err := s.Start(e.ctx, graph.MainAlias, "src_s", nil); err != nil || e.svcAwait(again).res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("a second run on main: %v", err)
	}
	if n := e.svcInt(`SELECT count(*) FROM kg_catalog`); n != 1 {
		t.Errorf("%d KGs, not one main", n)
	}
	e.src.mu.Lock()
	delete(e.src.readers, "src_s")
	e.src.mu.Unlock()
	if _, err := s.Start(e.ctx, graph.MainAlias, "src_s", nil); !svcCodeIs(err, kernel.CodeNotFound) {
		t.Errorf("a source without a reader: %v", err)
	}
}

// [REQ-713]
// The list of runs is newest first, picked by the KG and the stages, a page at a time; a KG that is not there and a stage that is not
// one are refused. A cancel of a run that is over or not there is refused, and a closed service starts nothing.
func TestSvcTheRunsAreListedAndAClosedServiceStartsNothing(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_s")
	s, _ := e.svcService("srv-a", nil)
	var nos []int64
	for i := 0; i < 3; i++ {
		no, err := s.Start(e.ctx, "svc", "src_s", nil)
		if err != nil {
			t.Fatal(err)
		}
		e.svcAwait(no)
		nos = append(nos, no)
	}
	page, err := s.List(e.ctx, ingestsvc.Filter{KG: "svc", Stages: []string{"succeeded"}, Limit: 2})
	if err != nil || len(page.Runs) != 2 || page.Runs[0].ID != nos[2] || page.Runs[1].ID != nos[1] || page.Next != nos[1] {
		t.Fatalf("the first page: %+v %v", page, err)
	}
	page, err = s.List(e.ctx, ingestsvc.Filter{Source: "src_s", Before: page.Next, Limit: 2})
	if err != nil || len(page.Runs) != 1 || page.Runs[0].ID != nos[0] || page.Next != 0 || page.Runs[0].Accept == nil {
		t.Fatalf("the last page: %+v %v", page, err)
	}
	if _, err := s.List(e.ctx, ingestsvc.Filter{KG: "kg-none"}); !svcCodeIs(err, graph.CodeKGNotFound) {
		t.Errorf("a list of a KG that is not there: %v", err)
	}
	if _, err := s.List(e.ctx, ingestsvc.Filter{Stages: []string{"running"}}); !svcCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a list of a stage that is not one: %v", err)
	}
	if err := s.Cancel(e.ctx, nos[0]); !svcCodeIs(err, ingest.CodeRunStage) {
		t.Errorf("a cancel of a run that is over: %v", err)
	}
	if _, err := s.Get(e.ctx, 999); !svcCodeIs(err, kernel.CodeNotFound) {
		t.Errorf("a run that is not there: %v", err)
	}
	if err := s.Close(time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Start(e.ctx, "svc", "src_s", nil); !svcCodeIs(err, ingestsvc.CodeServiceClosed) {
		t.Errorf("a start on a closed service: %v", err)
	}
	if _, err := ingestsvc.New(e.ctx, ingestsvc.Config{}); !svcCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a service of nothing: %v", err)
	}
	if _, err := ingestsvc.New(e.ctx, ingestsvc.Config{Store: e.store, KGs: e.kgs, Sources: e.src, Registry: e.reg, Keys: graph.NewTestKeyProvider("svc"),
		Clock: kernel.NewManualClock(svcT0), IDs: kernel.NewSequentialIDs()}); !svcCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a service that holds runs as no one: %v", err)
	}
	if ingestsvc.ClassOf(errors.New("plain")) != ingest.EndProduct {
		t.Error("an error that says no class is not the product's")
	}
}
