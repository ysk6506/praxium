package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of what a server holds of the definitions and of the following of the head (ADR-0152) that need no database. Every helper
// and type they add starts with hld, so that none meets a name of another test file of this folder.

// hldStandard is the standard model.
func hldStandard(t *testing.T) *model.Registry {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// hldRead is the bundle the reader of the folder gives (dir "" is no folder).
func hldRead(t *testing.T, r heldReader) *held {
	t.Helper()
	got, err := r.read(context.Background())
	if err != nil {
		t.Fatalf("the bundle of %q: %v", r.dir, err)
	}
	return got
}

// hldHeadEntries are the entries of the head of the definitions of a folder.
func hldHeadEntries(t *testing.T, d wiring, dir string) definitions.Set {
	t.Helper()
	st, err := openModelState(dir, true, d.deps)
	if err != nil || !st.hasHead {
		t.Fatalf("the head of %s: %v", dir, err)
	}
	return st.head
}

// hldBranchOnly makes definitions in a folder that have a branch and no set: nothing was merged yet.
func hldBranchOnly(t *testing.T, d wiring, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	disk, err := openDefinitionsDisk(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := definitionsfile.Open(disk)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := definitions.New(definitions.Config{Store: store, Clock: d.clock, IDs: d.ids})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.CreateBranch(context.Background(), definitions.CreateBranchInput{Name: "review/hld", Actor: definitions.Actor{ID: "test"}}); err != nil {
		t.Fatal(err)
	}
}

// [REQ-794]
func TestHldTheEffectiveHashOfASetWithoutItemsIsTheHashOfTheStandardModel(t *testing.T) {
	d := modelWiring(t)
	std := hldStandard(t)
	empty := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(empty, 0o750); err != nil {
		t.Fatal(err)
	}
	branchOnly := filepath.Join(t.TempDir(), "data")
	hldBranchOnly(t, d, branchOnly)
	for name, dir := range map[string]string{"no folder": "", "a folder without definitions": empty, "definitions with no set merged": branchOnly} {
		got := hldRead(t, heldReader{dir: dir, d: d.deps})
		if got.setNo != 0 || got.setHash != std.Hash() || got.reg.Hash() != std.Hash() || got.plans != nil || got.store.Registry != nil {
			t.Errorf("%s: D-%d %s, model %s, %d plans; want D-0 and the hash of the standard model %s", name, got.setNo, got.setHash, got.reg.Hash(),
				len(got.plans), std.Hash())
		}
	}
	if _, err := os.Stat(filepath.Join(empty, definitionsfile.FileName)); err == nil {
		t.Error("reading the definitions made the file")
	}

	dir, _ := appliedFolder(t, d)
	got := hldRead(t, heldReader{dir: dir, d: d.deps})
	head := hldHeadEntries(t, d, dir)
	want, err := definitions.SetHash(std.Hash().String(), head.Entries)
	if err != nil {
		t.Fatal(err)
	}
	if got.setNo != head.No || got.setHash.String() != want || got.setHash == std.Hash() || got.setHash == got.reg.Hash() {
		t.Errorf("a set with items: D-%d %s, want D-%d %s (the content hash of its items on the standard model of this build)", got.setNo, got.setHash,
			head.No, want)
	}
	server, ok := got.reg.ObjectTypeByName("PhysicalServer")
	if !ok || !strings.Contains(strings.Join(got.reg.PropertyNames(server.ID), ","), "org.management_department") {
		t.Error("the model of the bundle lacks the organization property of the set")
	}
	if again := hldRead(t, heldReader{dir: dir, d: d.deps}); again.setHash != got.setHash || again.reg.Hash() != got.reg.Hash() {
		t.Errorf("the same set read again: %s %s, then %s %s", got.setHash, got.reg.Hash(), again.setHash, again.reg.Hash())
	}
}

// [REQ-794]
func TestHldTheModelOfTheStorageIsTheModelOfTheSetWithTheSettingsOfTheStore(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	base, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	got := hldRead(t, heldReader{dir: dir, d: d.deps, base: base})
	m := got.store
	std, err := base(kernel.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	if m.Registry != got.reg || m.DefinitionSet != got.setHash || m.DefinitionSetNo != got.setNo || m.WithStats != std.WithStats || len(m.Search) == 0 {
		t.Errorf("the model of the storage: registry %t, set %s D-%d, statistics %t, %d searched; want the bundle's %s D-%d and the store's statistics %t",
			m.Registry == got.reg, m.DefinitionSet, m.DefinitionSetNo, m.WithStats, len(m.Search), got.setHash, got.setNo, std.WithStats)
	}
	noModel := func(kernel.Hash) (pgstore.SchemaModel, error) {
		return pgstore.SchemaModel{}, errors.New("the store has no model")
	}
	if _, err := (heldReader{dir: dir, d: d.deps, base: noModel}).read(context.Background()); err == nil {
		t.Error("a store that gives no model gave a bundle")
	}
	h := &holder{}
	if _, err := h.models(got.setHash); err == nil {
		t.Error("a holder that holds nothing gives a model")
	}
	h.cur.Store(got)
	for _, hash := range []kernel.Hash{got.setHash, got.reg.Hash(), {}} {
		if gave, err := h.models(hash); err != nil || gave.DefinitionSet != got.setHash || gave.Registry != got.reg {
			t.Errorf("the provider for %s: %v %v; want the model of the held set for every hash", hash, gave.DefinitionSet, err)
		}
	}
	if h.setHash() != got.setHash || h.registry() != got.reg || h.mcpInfo().ModelHash != got.reg.Hash().String() {
		t.Errorf("what the holder gives the routes: %s %s %+v", h.setHash(), h.registry().Hash(), h.mcpInfo())
	}
}

// hldStoreItem puts one item into the definitions of a folder as it is, as definitions that came from somewhere else could be.
func hldStoreItem(t *testing.T, d wiring, dir string, ch definitions.Change) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	disk, err := openDefinitionsDisk(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := definitionsfile.Open(disk)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := definitions.New(definitions.Config{Store: store, Clock: d.clock, IDs: d.ids})
	if err != nil {
		t.Fatal(err)
	}
	head, _, err := svc.Head(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Apply(context.Background(), definitions.ApplyInput{ExpectHead: head.No, Actor: definitions.Actor{ID: "test"},
		Changes: []definitions.Change{ch}}); err != nil {
		t.Fatal(err)
	}
}

// [REQ-793] [REQ-369]
func TestHldASetThatCannotBePutTogetherRefusesTheStartAndSaysHowToGoOn(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	hldStoreItem(t, d, dir, definitions.Change{Kind: ingest.ItemKindSource, Name: "src_asset_ledger", SchemaVersion: ingest.ItemSchemaVersion, Body: []byte(ledgerSource)})
	hldStoreItem(t, d, dir, definitions.Change{Kind: ingest.ItemKindMapping, Name: "src_asset_ledger", SchemaVersion: ingest.ItemSchemaVersion,
		Body: []byte(strings.Replace(ledgerMapping, "%s", "org.no_such_attribute", 1))})
	_, err := heldReader{dir: dir, d: d.deps}.read(context.Background())
	var he *heldError
	if !errors.As(err, &he) || !he.compile || !strings.Contains(err.Error(), "cannot be used") {
		t.Fatalf("a mapping that does not compile: %v", err)
	}
	if errors.Unwrap(he) == nil {
		t.Error("the refusal does not give its cause")
	}
	start := he.atStart().Error()
	for _, want := range []string{"cannot start", "do not compile", "org.no_such_attribute", "praxium ingest import", "move definitions.json away"} {
		if !strings.Contains(start, want) {
			t.Errorf("the refusal of the start lacks %q: %s", want, start)
		}
	}
	unreadable := filepath.Join(t.TempDir(), "data")
	hldStoreItem(t, d, unreadable, definitions.Change{Kind: ingest.ItemKindSource, Name: "src_broken", SchemaVersion: ingest.ItemSchemaVersion, Body: []byte(`{}`)})
	if _, err := (heldReader{dir: unreadable, d: d.deps}).read(context.Background()); !errors.As(err, &he) || he.compile {
		t.Fatalf("a stored source that cannot be read: %v", err)
	}
	broken := filepath.Join(t.TempDir(), "data")
	putOverlay(t, d, broken, "ot.no_such_type", `{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.no_such_type"},"properties":[
	  {"id":"pr.org.no_such_type.x","attr_no":100000,"name":"org.x","value_type":"vt.string","change_class":"slow"}]}`)
	_, err = heldReader{dir: broken, d: d.deps}.read(context.Background())
	if !errors.As(err, &he) || he.compile || !strings.Contains(he.atStart().Error(), "praxium model show -data-dir "+broken) {
		t.Fatalf("an overlay with no target: %v", err)
	}
}

// hldShapes is a store with a physical shape as the following sees it: what its steps give, and what they were given.
type hldShapes struct {
	h           *holder
	kgs         []kgFollowed
	fail        error
	moved       []kgFollowed
	added       int
	movedCalls  int
	stagedSaw   *held
	leftWhenMov map[graph.KGID]bool
}

func (s *hldShapes) addShapes(_ context.Context, _ *held) ([]kgFollowed, error) {
	s.added++
	s.stagedSaw = s.h.staged.Load()
	return append([]kgFollowed(nil), s.kgs...), s.fail
}

func (s *hldShapes) moveDefinitions(_ context.Context, _ *held, left map[graph.KGID]bool) []kgFollowed {
	s.movedCalls++
	s.leftWhenMov = left
	return s.moved
}

// hldKG is a KG id of the tests.
func hldKG(t *testing.T, text string) graph.KGID {
	t.Helper()
	id, err := kernel.ParseID[graph.KGKind](text)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// hldBundle is a bundle of the set no over the standard model.
func hldBundle(t *testing.T, no int64) *held {
	t.Helper()
	h, err := kernel.ContentHash([]any{"hld", no})
	if err != nil {
		t.Fatal(err)
	}
	return &held{setNo: no, setHash: h, reg: hldStandard(t), store: pgstore.SchemaModel{DefinitionSetNo: no, DefinitionSet: h}}
}

// [REQ-793]
func TestHldAFollowingKeepsTheBundleItHoldsWhenTheSetFailsOrAKGIsNotAnAddition(t *testing.T) {
	ctx := context.Background()
	a, b := hldKG(t, "kg-00000000000000a1"), hldKG(t, "kg-00000000000000b2")
	first, next := hldBundle(t, 1), hldBundle(t, 2)
	h := &holder{}
	h.cur.Store(first)
	broken := &following{h: h, read: func(context.Context) (*held, error) { return nil, errors.New("the file is damaged") }}
	if _, err := broken.follow(ctx, false); err == nil || h.now() != first {
		t.Fatalf("a set that cannot be read: %v, holds D-%d", err, h.now().setNo)
	}

	shapes := &hldShapes{h: h, kgs: []kgFollowed{{kg: a, adjusted: true}, {kg: b, reason: "the difference is not an addition", notAdditive: true}}}
	f := &following{h: h, kgs: shapes, read: func(context.Context) (*held, error) { return next, nil }}
	out, err := f.follow(ctx, false)
	if err != nil || out.swapped || h.now() != first || shapes.movedCalls != 0 || len(out.kgs) != 2 || out.kgs[1].reason == "" || out.setNo != 2 {
		t.Fatalf("a KG that is not an addition keeps the bundle: %+v %v, holds D-%d, moves %d", out, err, h.now().setNo, shapes.movedCalls)
	}
	if shapes.stagedSaw != next || h.staged.Load() != nil {
		t.Errorf("the provider gives the set being followed while the shapes are added, and only then: %v %v", shapes.stagedSaw, h.staged.Load())
	}
	shapes.kgs, shapes.fail = []kgFollowed{{kg: a, adjusted: true}}, errors.New("cannot adjust the storage schema of KG x")
	if out, err := f.follow(ctx, false); err != nil || out.swapped || h.now() != first || out.failed == nil {
		t.Fatalf("a KG that failed keeps the bundle: %+v %v", out, err)
	}

	shapes.kgs, shapes.fail = []kgFollowed{{kg: a, adjusted: true}, {kg: b, reason: "not_additive: x", notAdditive: true}}, nil
	shapes.moved = []kgFollowed{{kg: a, moved: true}}
	out, err = f.follow(ctx, true)
	if err != nil || !out.swapped || h.now() != next || shapes.movedCalls != 1 || !shapes.leftWhenMov[b] || shapes.leftWhenMov[a] || len(out.kgs) != 3 {
		t.Fatalf("at the start the set is held and the KG is left with its reason: %+v %v, holds D-%d, left %v", out, err, h.now().setNo, shapes.leftWhenMov)
	}
	added := shapes.added
	if out, err := f.follow(ctx, false); err != nil || out.swapped || shapes.added != added || shapes.movedCalls != 1 {
		t.Fatalf("the head that is held is the end: %+v %v", out, err)
	}
	third := hldBundle(t, 3)
	shapes.kgs = []kgFollowed{{kg: a, adjusted: true}, {kg: b, adjusted: true}}
	f.read = func(context.Context) (*held, error) { return third, nil }
	if out, err := f.follow(ctx, false); err != nil || !out.swapped || h.now() != third || shapes.movedCalls != 2 {
		t.Fatalf("a following whose KGs were all added to holds the set: %+v %v", out, err)
	}

	plain := &following{h: &holder{}, read: func(context.Context) (*held, error) { return next, nil }}
	if out, err := plain.follow(ctx, true); err != nil || !out.swapped || out.kgs != nil || plain.h.now() != next {
		t.Fatalf("a store with no physical shape holds the set and takes no step: %+v %v", out, err)
	}
}

// [REQ-793]
func TestHldACallThatComesWhileAFollowingRunsTakesItsResult(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	reads := 0
	var mu sync.Mutex
	next := hldBundle(t, 3)
	f := &following{h: &holder{}, read: func(context.Context) (*held, error) {
		mu.Lock()
		reads++
		mu.Unlock()
		close(entered)
		<-release
		return next, nil
	}}
	results := make(chan followResult, 2)
	go func() {
		out, _ := f.follow(context.Background(), true)
		results <- out
	}()
	<-entered
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.follow(cancelled, false); !errors.Is(err, context.Canceled) {
		t.Errorf("a caller that stops waiting: %v", err)
	}
	go func() {
		out, _ := f.follow(context.Background(), false)
		results <- out
	}()
	for waiting := 0; waiting < 2; {
		runtime.Gosched()
		f.mu.Lock()
		waiting = f.inflight.waiting
		f.mu.Unlock()
	}
	close(release)
	one, two := <-results, <-results
	mu.Lock()
	defer mu.Unlock()
	if reads != 1 || !one.swapped || !two.swapped || one.setNo != 3 || two.setNo != 3 {
		t.Fatalf("the set was read %d times; the calls got %+v and %+v", reads, one, two)
	}
}
