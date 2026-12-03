package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/devauth"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the following of the head while a server runs that need no database (ADR-0162): the mark of the head, the followings that
// share one, the bundles the runs hold, the period and what a server says of it. Every helper and type they add starts with rld, and the
// types declare no method of a name another test file of this folder declares or calls.

// rldHead is a head the tests change: its mark, the bundle a reading gives (or the error), how many readings there were, and a reading
// or a mark the test holds until it lets it go.
type rldHead struct {
	mu       sync.Mutex
	mark     string
	next     *held
	err      error
	reads    int
	marks    int
	holdRead chan struct{}
	inRead   chan struct{}
	holdMark chan struct{}
	inMark   chan struct{}
}

func (r *rldHead) rldMark(context.Context) (string, error) {
	r.mu.Lock()
	r.marks++
	mark, hold, in := r.mark, r.holdMark, r.inMark
	r.holdMark = nil
	r.mu.Unlock()
	if hold != nil {
		close(in)
		<-hold
	}
	return mark, nil
}

func (r *rldHead) rldRead(context.Context) (*held, error) {
	r.mu.Lock()
	r.reads++
	next, err, hold, in := r.next, r.err, r.holdRead, r.inRead
	r.holdRead = nil
	r.mu.Unlock()
	if hold != nil {
		close(in)
		<-hold
	}
	return next, err
}

func (r *rldHead) rldSet(mark string, next *held, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mark, r.next, r.err = mark, next, err
}

func (r *rldHead) rldReads() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reads
}

// rldHoldReading makes the next reading of the head wait inside it: in is closed once it does, and closing the result lets it go.
func (r *rldHead) rldHoldReading() (in, release chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.holdRead, r.inRead = make(chan struct{}), make(chan struct{})
	return r.inRead, r.holdRead
}

// rldHoldMarking makes the next reading of the mark wait inside it, as rldHoldReading.
func (r *rldHead) rldHoldMarking() (in, release chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.holdMark, r.inMark = make(chan struct{}), make(chan struct{})
	return r.inMark, r.holdMark
}

// rldFollowing is a following of a store without a physical shape over the head.
func rldFollowing(r *rldHead) *following {
	return &following{h: &holder{}, read: r.rldRead, mark: r.rldMark, clock: kernel.NewManualClock(time.Unix(5000, 0))}
}

// [REQ-796]
// A following reads the mark of the head first and the head only when the mark is another than the one of the set the server holds: a
// period that finds the same mark reads nothing, and once in markSafetyEvery it reads all the same (a coarse time can keep the mark of a
// replaced file). A forced following (a reload) reads whatever the mark says. A head that cannot be put together keeps the set held, is
// said, and is not read again while its mark stays; a corrected one (another mark) is held at the next following.
func TestRldAFollowingReadsTheHeadOnlyWhenItsMarkChangesAndOnceInSixtyAllTheSame(t *testing.T) {
	ctx := context.Background()
	head := &rldHead{}
	one, two := hldBundle(t, 1), hldBundle(t, 2)
	head.rldSet("m1", one, nil)
	f := rldFollowing(head)
	if out, err := f.follow(ctx, true); err != nil || !out.swapped || f.h.now() != one {
		t.Fatalf("the start: %+v %v", out, err)
	}
	for i := 1; i < markSafetyEvery; i++ {
		if out, err := f.follow(ctx, false); err != nil || out.swapped || out.setNo != 1 {
			t.Fatalf("a period with the same mark: %+v %v", out, err)
		}
	}
	if head.rldReads() != 1 {
		t.Fatalf("the head was read %d times while its mark stayed, not once", head.rldReads())
	}
	if _, err := f.follow(ctx, false); err != nil || head.rldReads() != 2 {
		t.Fatalf("the following after %d with the same mark reads the head: %d reads %v", markSafetyEvery-1, head.rldReads(), err)
	}
	if _, err := f.followAfter(ctx, true); err != nil || head.rldReads() != 3 {
		t.Fatalf("a reload reads the head whatever the mark: %d reads %v", head.rldReads(), err)
	}

	broken := &heldError{dir: "data", cause: errors.New("the file is damaged")}
	head.rldSet("m2", nil, broken)
	if _, err := f.follow(ctx, false); !errors.As(err, new(*heldError)) || f.h.now() != one {
		t.Fatalf("a head that cannot be put together: %v, holds D-%d", err, f.h.now().setNo)
	}
	if _, err := f.follow(ctx, false); !errors.As(err, new(*heldError)) || head.rldReads() != 4 {
		t.Fatalf("the same broken head is not read again: %d reads %v", head.rldReads(), err)
	}
	if st := f.state(); st.failure == nil || st.hasHead || !st.at.Equal(time.Unix(5000, 0)) {
		t.Fatalf("the state of a broken head: %+v", st)
	}
	desk := definitionsDesk{f: f, h: f.h, folder: true}
	if sum := desk.Summary(); sum.HeadFollowed || sum.HeldNo != 1 {
		t.Errorf("the readiness says the head is not held: %+v", sum)
	}
	if st, err := desk.Status(ctx); err != nil || st.Failure == nil || st.Failure.Code != "definitions_unusable" || !strings.Contains(st.Failure.Message, "damaged") ||
		st.Head != nil || st.Held.No != 1 || st.Store != "file" {
		t.Fatalf("the status of a broken head: %+v %v", st, err)
	}
	head.rldSet("m3", two, nil)
	if out, err := f.follow(ctx, false); err != nil || !out.swapped || f.h.now() != two || head.rldReads() != 5 {
		t.Fatalf("a corrected head is held at the next following: %+v %v, %d reads", out, err, head.rldReads())
	}
	if st, err := desk.Status(ctx); err != nil || st.Failure != nil || st.Head == nil || st.Head.No != 2 || st.Held.No != 2 {
		t.Errorf("the status after the correction: %+v %v", st, err)
	}
}

// [REQ-796]
// A reload and a period that meet run one following at a time (ADR-0162): a period that comes while a reload follows takes its result, and
// so does any period that comes while a following runs. A run or a reload that comes while a following runs waits for it and takes the
// next one, which reads the head again (it may have been merged since that one read it); every such call that came meanwhile shares it,
// and a period that comes then runs it for them. The readings are held by the test, so the order is the test's.
func TestRldAReloadAndAPeriodThatMeetRunOneFollowingAtATime(t *testing.T) {
	ctx := context.Background()
	head := &rldHead{}
	head.rldSet("m1", hldBundle(t, 1), nil)
	f := rldFollowing(head)
	inRead, letRead := head.rldHoldReading()
	reload := make(chan followResult, 1)
	go func() { out, _ := f.followAfter(ctx, true); reload <- out }()
	<-inRead
	period := make(chan followResult, 1)
	go func() { out, _ := f.follow(ctx, false); period <- out }()
	rldWaitFor(t, f, func(c *followCall) bool { return c != nil && c.waiting == 1 })
	close(letRead)
	if a, b := <-reload, <-period; !a.swapped || !b.swapped || head.rldReads() != 1 {
		t.Fatalf("a period that came while a reload followed: %+v %+v, %d reads", a, b, head.rldReads())
	}

	head.rldSet("m2", hldBundle(t, 2), nil)
	inRead, letRead = head.rldHoldReading()
	go func() { out, _ := f.follow(ctx, false); period <- out }()
	<-inRead
	later := make(chan followResult, 2)
	for i := 0; i < 2; i++ {
		go func() { out, _ := f.followAfter(ctx, i == 0); later <- out }()
	}
	rldWaitNext(t, f, 2)
	head.rldSet("m3", hldBundle(t, 3), nil)
	close(letRead)
	if out := <-period; out.setNo != 2 {
		t.Fatalf("the period that read D-2: %+v", out)
	}
	one, two := <-later, <-later
	if one.setNo != 3 || two.setNo != 3 || head.rldReads() != 3 || f.h.now().setNo != 3 {
		t.Fatalf("a reload and a run that came while D-2 was read take the next following: %+v %+v, %d reads, holds D-%d", one, two, head.rldReads(),
			f.h.now().setNo)
	}

	cancelled, cancel := context.WithCancel(ctx)
	inRead, letRead = head.rldHoldReading()
	head.rldSet("m4", hldBundle(t, 4), nil)
	go func() { _, _ = f.follow(ctx, false) }()
	<-inRead
	cancel()
	if _, err := f.followAfter(cancelled, false); !errors.Is(err, context.Canceled) {
		t.Errorf("a run that stops waiting: %v", err)
	}
	close(letRead)
	rldWaitFor(t, f, func(c *followCall) bool { return c == nil })
	if out, err := f.follow(ctx, false); err != nil || out.setNo != 4 || head.rldReads() != 4 || f.next != nil {
		t.Errorf("a period after a call that stopped waiting runs the following it left: %+v %v, %d reads, left %v", out, err, head.rldReads(), f.next)
	}
}

// rldWaitFor returns once the following that runs is as cond says; the following is held by the test meanwhile.
func rldWaitFor(t *testing.T, f *following, cond func(*followCall) bool) {
	t.Helper()
	for i := 0; i < 2000; i++ {
		f.mu.Lock()
		ok := cond(f.inflight)
		f.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the following never came to the state the test waits for")
}

// rldWaitNext returns once n calls wait for the next following.
func rldWaitNext(t *testing.T, f *following, n int) {
	t.Helper()
	for i := 0; i < 2000; i++ {
		f.mu.Lock()
		ok := f.next != nil && f.next.waiting == n
		f.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the calls do not wait for the next following")
}

// [REQ-796]
// While a run reads by a set, the provider of the store gives the model of that set for its hash, after the server holds another one, so
// that the KG that writes with it is judged by the model the run writes with; every other hash gets the model held. The store drops what it
// kept when that changes: when the last run of a set that is not held lets it go, and when a run keeps a set that is not held; a run that
// keeps the set held changes nothing. A run lets its set go once, however often it is told to.
func TestRldTheHolderGivesTheModelOfTheSetOfARunUntilTheRunEnds(t *testing.T) {
	one, two := hldBundle(t, 1), hldBundle(t, 2)
	h := &holder{}
	forgot := 0
	h.forget = func() { forgot++ }
	h.cur.Store(one)
	first := h.take(one)
	second := h.take(one)
	if forgot != 0 {
		t.Fatalf("runs that keep the set held dropped what the store kept %d times", forgot)
	}
	h.cur.Store(two)
	for _, c := range []struct {
		hash kernel.Hash
		want *held
	}{{one.setHash, one}, {two.setHash, two}, {kernel.Hash{}, two}} {
		if got, err := h.models(c.hash); err != nil || got.DefinitionSet != c.want.setHash {
			t.Errorf("the provider for %s: %s %v, want the model of D-%d", c.hash, got.DefinitionSet, err, c.want.setNo)
		}
	}
	first()
	first()
	if got, _ := h.models(one.setHash); got.DefinitionSet != one.setHash || forgot != 0 {
		t.Fatalf("a set is let go while a run still reads by it: %s, dropped %d", got.DefinitionSet, forgot)
	}
	second()
	if got, _ := h.models(one.setHash); got.DefinitionSet != two.setHash || forgot != 1 {
		t.Fatalf("once its last run ends the set gets the model held: %s, dropped %d", got.DefinitionSet, forgot)
	}
	late := h.take(one)
	if forgot != 2 {
		t.Errorf("a run that keeps a set that is not held drops what the store kept: %d", forgot)
	}
	late()
	if forgot != 3 {
		t.Errorf("and so does its end: %d", forgot)
	}
	if got, err := h.models(kernel.Hash{}); err != nil || got.DefinitionSet != two.setHash {
		t.Errorf("the provider with nothing kept: %s %v", got.DefinitionSet, err)
	}
}

// [REQ-796]
// The period follows the head at each tick until it is stopped: it says when the server holds another set, and once (not at every tick)
// when a head cannot be held, until it can again.
func TestRldThePeriodFollowsAtEachTickAndSaysAFailureOnce(t *testing.T) {
	head := &rldHead{}
	head.rldSet("m1", hldBundle(t, 1), nil)
	f := rldFollowing(head)
	if _, err := f.follow(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	logs, logged := logFile(t)
	log := slog.New(slog.NewTextHandler(logs, nil))
	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { pollDefinitions(ctx, f, ticks, log); close(done) }()
	tick := func() { rldTick(t, f, head, ticks) }
	head.rldSet("m2", hldBundle(t, 2), nil)
	tick()
	head.rldSet("m3", nil, &heldError{dir: "data", cause: errors.New("the file is damaged")})
	tick()
	tick()
	head.rldSet("m4", nil, &heldError{dir: "data", cause: errors.New("another fault")})
	tick()
	head.rldSet("m5", hldBundle(t, 5), nil)
	tick()
	cancel()
	<-done
	text := logged()
	if strings.Count(text, "holds the definitions of the head") != 2 || strings.Count(text, "keeps the definitions it holds") != 2 ||
		strings.Count(text, "damaged") != 1 || f.h.now().setNo != 5 {
		t.Errorf("the period said:\n%s\nand holds D-%d", text, f.h.now().setNo)
	}
}

// rldTick sends a tick to the period and returns once the following it made ended: the following reads the mark when it begins and is
// no longer the one that runs when it ends.
func rldTick(t *testing.T, f *following, head *rldHead, ticks chan<- time.Time) {
	t.Helper()
	head.mu.Lock()
	before := head.marks
	head.mu.Unlock()
	ticks <- time.Unix(0, 0)
	for i := 0; i < 2000; i++ {
		head.mu.Lock()
		marked := head.marks > before
		head.mu.Unlock()
		f.mu.Lock()
		ended := f.inflight == nil
		f.mu.Unlock()
		if marked && ended {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the following of the tick did not end")
}

// [REQ-796]
// The mark of the definitions of a folder is read without opening the file and changes when a write renames a new file into place, even
// one of the same size and time. A following reads the mark before the head, so a file replaced between the two is read in full, the new
// one, and the next following reads it again (its mark is not the one kept) and finds the set it holds: the server never holds a set the
// file did not have, nor misses the last one.
func TestRldTheMarkOfAFolderIsReadBeforeTheHeadSoAReplacedFileIsNotMissed(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	disk, err := openDefinitionsDisk(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := disk.Mark("nothing.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the mark of a file that is not there: %v", err)
	}
	before, err := definitionsfile.HeadMark(disk)
	if err != nil || !strings.Contains(before, ":") {
		t.Fatalf("the mark of the folder: %q %v", before, err)
	}
	path := filepath.Join(dir, definitionsfile.FileName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	same := filepath.Join(dir, "copy.tmp")
	if err := os.WriteFile(same, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(same, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(same, path); err != nil {
		t.Fatal(err)
	}
	if again, err := definitionsfile.HeadMark(disk); err != nil || again == before {
		t.Fatalf("a file of the same size and time renamed into place keeps the mark %q: %v", again, err)
	}

	r := heldReader{dir: dir, d: d.deps}
	f := &following{h: &holder{}, read: r.read}
	replaced := false
	f.mark = func(ctx context.Context) (string, error) {
		mark, err := headMarkOf(dir)(ctx)
		if !replaced {
			replaced = true
			more := strings.Replace(orgModel, `{"name": "org.introduced_year", "value_type": "integer"}`,
				`{"name": "org.introduced_year", "value_type": "integer"}, {"name": "org.rld_rack_row", "value_type": "string"}`, 1)
			if code, out, errOut := modelCmd(t, d, "apply", "-file", writeModelFile(t, more), "-data-dir", dir); code != exitOK {
				t.Errorf("the apply between the mark and the head: %d %s%s", code, out, errOut)
			}
		}
		return mark, err
	}
	if out, err := f.follow(context.Background(), true); err != nil || out.setNo != 2 || f.h.now().setNo != 2 {
		t.Fatalf("the following that read the mark before the apply: %+v %v", out, err)
	}
	if out, err := f.follow(context.Background(), false); err != nil || out.swapped || out.setNo != 2 || f.st.settled == "" {
		t.Fatalf("the next following reads the head again and finds the set it holds: %+v %v", out, err)
	}
	if out, err := f.follow(context.Background(), false); err != nil || out.swapped || f.st.skips != 1 {
		t.Fatalf("and the one after it reads the mark alone: %+v %v, skipped %d", out, err, f.st.skips)
	}
}

// [REQ-796] [REQ-793]
// The reading of the head is outside the requests (ADR-0162): while a reload follows and its reading of the head is held, the readiness
// probe and a route of the model answer at once with the bundle held, and the reload answers once the following ended, with the set it
// holds then.
func TestRldReadsGoOnWhileAFollowingReadsTheHead(t *testing.T) {
	head := &rldHead{}
	head.rldSet("m1", hldBundle(t, 1), nil)
	f := rldFollowing(head)
	if _, err := f.follow(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	authn, err := devauth.New(devauth.Config{Mode: devauth.ModeDevelopment, Token: fakeToken, Roles: []access.Role{access.RoleViewer, access.RoleOperator}})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := httpapi.New(httpapi.Config{Model: f.h.registry, Authenticator: authn, Definitions: definitionsDesk{f: f, h: f.h, folder: true},
		Clock: kernel.NewManualClock(time.Unix(5000, 0)), IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.DiscardHandler), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	call := func(method, target string, headers ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.Header.Set("Authorization", "Bearer "+fakeToken)
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	head.rldSet("m2", hldBundle(t, 2), nil)
	inRead, letRead := head.rldHoldReading()
	reloaded := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		reloaded <- call(http.MethodPost, "/v1/definitions:reload", "Idempotency-Key", "rld-reload-0001")
	}()
	<-inRead
	for _, target := range []string{"/v1/health/ready", "/v1/object-types/ot.physical_server"} {
		if rec := call(http.MethodGet, target); rec.Code != http.StatusOK {
			t.Errorf("%s while the head is read: %d %s", target, rec.Code, rec.Body.String())
		}
	}
	if f.h.now().setNo != 1 {
		t.Fatalf("the server holds D-%d while it reads the head", f.h.now().setNo)
	}
	close(letRead)
	rec := <-reloaded
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"held":{"set_hash":"`+hldBundle(t, 2).setHash.String()+`","set_no":2}`) {
		t.Errorf("the reload: %d %s", rec.Code, rec.Body.String())
	}
}
