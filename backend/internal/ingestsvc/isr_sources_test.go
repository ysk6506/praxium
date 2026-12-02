package ingestsvc_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of what the REST routes read of the service besides the runs (ADR-0135): the sources of the definitions, and the words the
// service says a refusal in. The definitions, the rows and the names are made up. Every helper and type they add starts with isr.

// isrCatalog is a Sources that also reads the sources of the definitions without a Begin; defined counts the reads.
type isrCatalog struct {
	*svcSources
	err     error
	defined int
}

func (c *isrCatalog) Defined(context.Context) ([]ingest.Source, error) {
	c.defined++
	if c.err != nil {
		return nil, c.err
	}
	var out []ingest.Source
	for _, p := range c.plans {
		out = append(out, p.Source)
	}
	// a source of two mappings is given twice: the service gives it once
	return append(out, out...), nil
}

// [REQ-717]
// The sources of the definitions are read by their ids with what their definition says of them (never how they are reached) and the run
// each had last in any KG; a source with no run has none, and a source that is not in the definitions is not found. The same is read
// from a Sources that has a Defined (no Begin) and from one that has not (a Begin and its plans).
func TestIsrTheSourcesOfTheDefinitionsAreReadWithTheirLastRun(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	e.svcDefineSmall("src_s")
	s, _ := e.svcService("srv-a", nil)
	sources, err := s.Sources(e.ctx)
	if err != nil || len(sources) != 2 || sources[0].ID != "src_inv" || sources[1].ID != "src_s" {
		t.Fatalf("the sources: %+v %v", sources, err)
	}
	inv := sources[0]
	if inv.Name != "inventory" || inv.Adapter != "file" || inv.Disabled || inv.LastRun != nil || len(inv.Datasets) != 3 || inv.Datasets[1].ID != "ds_servers" {
		t.Errorf("the source as read: %+v", inv)
	}
	no, err := s.Start(e.ctx, "svc", "src_s", []string{"first_apply"})
	if err != nil {
		t.Fatal(err)
	}
	e.svcAwait(no)
	got, err := s.Source(e.ctx, "src_s")
	if err != nil || got.LastRun == nil || got.LastRun.ID != no || got.LastRun.KG != e.kg.ID.String() || got.LastRun.Stage != string(ingest.RunSucceeded) ||
		got.LastRun.StartedAt.IsZero() || got.LastRun.EndedAt.IsZero() {
		t.Fatalf("the source after its run: %+v %v", got, err)
	}
	if other, err := s.Source(e.ctx, "src_inv"); err != nil || other.LastRun != nil {
		t.Errorf("a source that had no run has one: %+v %v", other, err)
	}
	if _, err := s.Source(e.ctx, "src_none"); !svcCodeIs(err, kernel.CodeNotFound) {
		t.Errorf("a source that is not there: %v", err)
	}
	// a Begin for each of the four reads, and the one of the start
	if e.src.begun != 5 {
		t.Errorf("a source with no Defined was read by %d Begins, 5 were asked for", e.src.begun)
	}
	cat := &isrCatalog{svcSources: e.src}
	cs, _ := e.svcService("srv-b", func(c *ingestsvc.Config) { c.Sources = cat })
	before := e.src.begun
	if list, err := cs.Sources(e.ctx); err != nil || len(list) != 2 || list[1].LastRun == nil || list[1].LastRun.ID != no {
		t.Fatalf("the sources by a Defined: %+v %v", list, err)
	}
	if one, err := cs.Source(e.ctx, "src_inv"); err != nil || one.ID != "src_inv" {
		t.Fatalf("one source by a Defined: %+v %v", one, err)
	}
	if cat.defined != 2 || e.src.begun != before {
		t.Errorf("the sources were read by %d Defined and %d Begins", cat.defined, e.src.begun-before)
	}
}

// [REQ-717]
// A read of the sources that cannot read the definitions says why, from a Defined and from a Begin; a Begin that cannot close does too.
func TestIsrAReadOfTheSourcesThatCannotReadTheDefinitionsSaysWhy(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_s")
	cat := &isrCatalog{svcSources: e.src, err: kernel.Errorf(kernel.CodeInvalidValue, "the definitions do not compile")}
	cs, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Sources = cat })
	if _, err := cs.Sources(e.ctx); !svcCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a Defined that fails: %v", err)
	}
	if _, err := cs.Source(e.ctx, "src_s"); !svcCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a Defined that fails, one source: %v", err)
	}
	s, _ := e.svcService("srv-b", nil)
	e.src.mu.Lock()
	e.src.beginErr = svcClassed{class: ingest.EndConfig}
	e.src.mu.Unlock()
	if _, err := s.Sources(e.ctx); err == nil || ingestsvc.ClassOf(err) != ingest.EndConfig {
		t.Errorf("a Begin that fails: %v", err)
	}
	e.src.mu.Lock()
	e.src.beginErr = nil
	e.src.mu.Unlock()
	closing := &isrClosing{svcSources: e.src}
	ks, _ := e.svcService("srv-c", func(c *ingestsvc.Config) { c.Sources = closing })
	if _, err := ks.Sources(e.ctx); err == nil || err.Error() != "closing failed" {
		t.Errorf("a setup that does not close: %v", err)
	}
	if _, err := s.Sources(e.ctx); err != nil {
		t.Errorf("sources of definitions that are fine: %v", err)
	}
	var fail *svcFailStore
	fs, _ := e.svcService("srv-d", func(c *ingestsvc.Config) {
		fail = &svcFailStore{Store: c.Store, fail: map[string]error{}}
		c.Store = fail
	})
	fail.svcFail("ListRuns", 0, svcBroken)
	if _, err := fs.Sources(e.ctx); err != svcBroken {
		t.Errorf("a read of the sources whose read of the runs failed: %v", err)
	}
	if _, err := fs.Source(e.ctx, "src_s"); err != svcBroken {
		t.Errorf("a read of one source whose read of the runs failed: %v", err)
	}
}

// isrClosing is a Sources whose setups fail to close.
type isrClosing struct{ *svcSources }

func (c *isrClosing) Begin(ctx context.Context) (ingestsvc.Setup, error) {
	setup, err := c.svcSources.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return isrUnclosable{setup}, nil
}

type isrUnclosable struct{ ingestsvc.Setup }

func (isrUnclosable) Close() error { return errors.New("closing failed") }

// [REQ-716]
// What a start accepts is refused as the accepting of a start (AcceptRefused) when it is not a reason the safeguards give, not a word of a
// reason code or too many; another invalid_value of a start is not. The codes and stages the routes name are the runner's, and a source
// id is judged by the grammar of ids.
func TestIsrARefusedAcceptIsToldApartFromOtherInvalidValues(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_s")
	s, _ := e.svcService("srv-a", nil)
	for name, accept := range map[string][]string{"unknown": {"not_a_reason"}, "bad word": {"Mass Loss"}, "too many": make([]string, ingestsvc.MaxAccept+1)} {
		_, err := s.Start(e.ctx, "svc", "src_s", accept)
		if !ingestsvc.AcceptRefused(err) || !svcCodeIs(err, kernel.CodeInvalidValue) || err.Error() == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.Start(e.ctx, "", "src_s", nil); !svcCodeIs(err, kernel.CodeInvalidValue) || ingestsvc.AcceptRefused(err) {
		t.Errorf("a start that names no KG: %v", err)
	}
	if ingestsvc.AcceptRefused(nil) || ingestsvc.AcceptRefused(errors.New("plain")) {
		t.Error("an error that is not a refusal of the accepting is one")
	}
	if got := ingestsvc.AcceptCodes(); !slices.Equal(got, []string{"computation_rules_changed", "definitions_changed", "first_apply", "incomplete", "mass_loss"}) {
		t.Errorf("the reasons a start may accept: %v", got)
	}
	stages := ingestsvc.StageNames()
	if len(stages) != 10 || stages[0] != "receiving" || stages[len(stages)-1] != "discarded" {
		t.Errorf("the stages: %v", stages)
	}
	if !ingestsvc.StageOver("succeeded") || ingestsvc.StageOver("applying") || ingestsvc.StageOver("running") {
		t.Error("a stage is judged over wrongly")
	}
	if !ingestsvc.ValidID("src_s") || ingestsvc.ValidID("Src S") || ingestsvc.ValidID("") {
		t.Error("an id is judged by a grammar that is not the one of ids")
	}
	if ingestsvc.CodeRunOpen != ingest.CodeRunOpen || ingestsvc.CodeRunStage != ingest.CodeRunStage || ingestsvc.EndConfig != ingest.EndConfig ||
		ingestsvc.EndTransient != ingest.EndTransient || ingestsvc.EndProduct != ingest.EndProduct {
		t.Error("a name the service gives is not the runner's")
	}
	if no, err := s.Start(e.ctx, "svc", "src_s", []string{"first_apply"}); err != nil || e.svcAwait(no).res.End.Stage != ingest.RunSucceeded {
		t.Errorf("a start that accepts a reason the safeguards give: %v", err)
	}
}
