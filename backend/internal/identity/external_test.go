package identity

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

const (
	exIssuer = "https://id.example.test"
	exSub    = "7c1f0e52-example-subject"
)

func exLogin(sub, username string, es ...access.Entitlement) access.ExternalLogin {
	return access.ExternalLogin{Issuer: exIssuer, Subject: sub, Username: username, DisplayName: "Kim Example", Entitlements: es}
}

func exViewer(key string, kgs ...string) access.Entitlement {
	return access.Entitlement{Role: access.RoleViewer, KGs: kgs, MaxGrade: access.GradeOpen, Key: key}
}

func (r *idtRig) managedGrants(name string) []access.Grant {
	r.t.Helper()
	all, err := r.svc.GrantsOf(r.ctx, name)
	if err != nil {
		r.t.Fatalf("grants of %s: %v", name, err)
	}
	var out []access.Grant
	for _, g := range all {
		if _, ok := managedKey(g); ok && g.Active(r.clock.Now()) {
			out = append(out, g)
		}
	}
	return out
}

// [REQ-160] [REQ-1286] A person of an identity provider is made on the first sign-in that gives a role, with the roles of its groups and one grant for each rule; the
// next sign-in with the same groups writes nothing.
func TestExternalFirstSignInMakesThePersonAndLaterOnesWriteNothing(t *testing.T) {
	r := idtNewRig(t)
	in := exLogin(exSub, "Kim.Example", exViewer("rule-a", "prod"))
	got, err := r.svc.SignInExternal(r.ctx, in)
	if err != nil {
		t.Fatalf("sign in: %v", err)
	}
	if got.Kind != access.SubjectPerson || !strings.HasPrefix(got.ID, "kim.example-") || len(got.Roles) != 1 || got.Roles[0] != access.RoleViewer || got.DisplayName != "Kim Example" {
		t.Fatalf("subject %+v", got)
	}
	grants := r.managedGrants(got.ID)
	if len(grants) != 1 || grants[0].Role != access.RoleViewer || len(grants[0].Scope.KGs) != 1 || grants[0].Scope.KGs[0] != "prod" || grants[0].GrantedBy != ExternalActor.ID {
		t.Fatalf("grants %+v", grants)
	}
	if !access.StandingOf(grants, got.Roles, r.clock.Now()).Read("prod").Any() || access.StandingOf(grants, got.Roles, r.clock.Now()).Read("other").Any() {
		t.Fatalf("the grant does not hold in prod only")
	}
	writes := r.store.writes(kindSubject) + r.store.writes(kindGrants) + r.store.writes(kindExternal)
	again, err := r.svc.SignInExternal(r.ctx, in)
	if err != nil || again.ID != got.ID {
		t.Fatalf("second sign-in: %+v, %v", again, err)
	}
	if after := r.store.writes(kindSubject) + r.store.writes(kindGrants) + r.store.writes(kindExternal); after != writes {
		t.Fatalf("a sign-in that changes nothing wrote %d records", after-writes)
	}
	list, _ := r.svc.ListPrincipals(r.ctx, access.SubjectPerson)
	if len(list) != 1 || list[0].ID != got.ID {
		t.Fatalf("principals %+v", list)
	}
}

// [REQ-160] [REQ-1286] A person that the rules give nothing is signed in with no role and nothing is made for them.
func TestExternalPersonWithNoRoleIsSignedInAndNothingIsKept(t *testing.T) {
	r := idtNewRig(t)
	got, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "lee"))
	if err != nil || len(got.Roles) != 0 || got.ID == "" {
		t.Fatalf("subject %+v, %v", got, err)
	}
	if list, _ := r.svc.ListPrincipals(r.ctx, access.SubjectPerson); len(list) != 0 {
		t.Fatalf("a person without a role was kept: %+v", list)
	}
	if n := r.store.writes(kindSubject) + r.store.writes(kindExternal) + r.store.writes(kindGrants); n != 0 {
		t.Fatalf("%d records written for a person with no role", n)
	}
}

// [REQ-160] [REQ-1286] When the person leaves the group the role and the grant that the rule made are taken back; a grant an administrator made stays.
func TestExternalLeavingTheGroupTakesBackTheRoleAndOnlyTheGrantsOfTheRules(t *testing.T) {
	r := idtNewRig(t)
	first, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("rule-a", "prod")))
	if err != nil {
		t.Fatal(err)
	}
	manual, err := r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: first.ID, Role: access.RoleViewer, Scope: access.Scope{KGs: []string{"lab"}}, Reason: "by hand"})
	if err != nil {
		t.Fatalf("manual grant: %v", err)
	}
	got, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim"))
	if err != nil || len(got.Roles) != 0 || got.ID != first.ID {
		t.Fatalf("after leaving: %+v, %v", got, err)
	}
	p := r.principalByName(first.ID)
	if len(p.Roles) != 0 {
		t.Fatalf("the record keeps roles %v", p.Roles)
	}
	if left := r.managedGrants(first.ID); len(left) != 0 {
		t.Fatalf("grants of the rule stay: %+v", left)
	}
	if g, _ := r.svc.GetGrant(r.ctx, manual.ID); !g.Active(r.clock.Now()) {
		t.Fatalf("the grant of an administrator was taken back")
	}
	// joining again gives the role back with a new grant, and the person reads what the rule says
	back, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("rule-a", "prod")))
	if err != nil || len(back.Roles) != 1 || len(r.managedGrants(first.ID)) != 1 {
		t.Fatalf("rejoin: %+v, %v", back, err)
	}
}

func (r *idtRig) principalByName(name string) access.Principal {
	r.t.Helper()
	list, err := r.svc.ListPrincipals(r.ctx, access.SubjectPerson)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, p := range list {
		if p.ID == name {
			return p
		}
	}
	r.t.Fatalf("no person %s in %+v", name, list)
	return access.Principal{}
}

// [REQ-160] [REQ-1286] A rule that changes (its key) replaces its grant, and two rules for one role make two grants.
func TestExternalChangedRulesReplaceTheirGrants(t *testing.T) {
	r := idtNewRig(t)
	first, _ := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("rule-a", "prod")))
	if _, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("rule-b", "lab"), exViewer("rule-c"))); err != nil {
		t.Fatal(err)
	}
	grants := r.managedGrants(first.ID)
	if len(grants) != 2 {
		t.Fatalf("grants %+v", grants)
	}
	for _, g := range grants {
		if g.Reason == externalReasonPrefix+"rule-a" {
			t.Fatalf("the grant of the old rule stays")
		}
	}
}

// [REQ-160] [REQ-1286] The same subject at two issuers is two people, and the same person with another user name keeps their record.
func TestExternalIdentityIsIssuerAndSubjectAndNeverTheUserName(t *testing.T) {
	r := idtNewRig(t)
	a, _ := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("k")))
	other := exLogin(exSub, "kim", exViewer("k"))
	other.Issuer = "https://other.example.test"
	b, err := r.svc.SignInExternal(r.ctx, other)
	if err != nil || a.ID == b.ID {
		t.Fatalf("two issuers: %q and %q, %v", a.ID, b.ID, err)
	}
	renamed, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim.new", exViewer("k")))
	if err != nil || renamed.ID != a.ID {
		t.Fatalf("a new user name made %q, want %q (%v)", renamed.ID, a.ID, err)
	}
	// the user name of another person never lands on a record of someone else
	c, _ := r.svc.SignInExternal(r.ctx, exLogin("another-subject", "kim", exViewer("k")))
	if c.ID == a.ID {
		t.Fatalf("two people share the record %q", c.ID)
	}
}

// [REQ-160] [REQ-1286] A disabled person is refused with the code of a disabled subject, as every token of a disabled owner is.
func TestExternalDisabledPersonIsRefused(t *testing.T) {
	r := idtNewRig(t)
	first, _ := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("k")))
	r.person("root2", access.RoleAdmin) // someone else remains to manage
	if _, err := r.svc.DisablePrincipal(r.ctx, idtAdmin, access.SubjectPerson, first.ID); err != nil {
		t.Fatalf("disable: %v", err)
	}
	_, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("k")))
	idtWantCode(t, "disabled person", err, access.CodeSubjectDisabled)
}

// [REQ-160] [REQ-1286] A person cannot get the role of a service account, and a name that an administrator took is never adopted.
func TestExternalRefusesWhatABuiltInRecordCouldNotHold(t *testing.T) {
	r := idtNewRig(t)
	_, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", access.Entitlement{Role: access.RoleIngester, Key: "x"}))
	idtWantCode(t, "ingester for a person", err, kernel.CodeInvalidValue)
	_, err = r.svc.SignInExternal(r.ctx, access.ExternalLogin{Subject: exSub})
	idtWantCode(t, "no issuer", err, kernel.CodeInvalidValue)

	key := externalKey(exIssuer, exSub)
	r.person(externalName("kim", key), access.RoleViewer) // an administrator made the very name
	_, err = r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("k")))
	idtWantCode(t, "a name that is taken", err, kernel.CodeInternal)
}

// [REQ-160] [REQ-1286] Sign-ins of the same person at the same time make one record and one grant for each rule.
func TestExternalConcurrentFirstSignInsMakeOneRecord(t *testing.T) {
	r := idtNewRig(t)
	var wg sync.WaitGroup
	ids := make(chan string, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("k", "prod")))
			if err != nil {
				t.Errorf("sign in: %v", err)
				return
			}
			ids <- got.ID
		}()
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 {
		t.Fatalf("names %v", seen)
	}
	list, _ := r.svc.ListPrincipals(r.ctx, access.SubjectPerson)
	if len(list) != 1 {
		t.Fatalf("%d records", len(list))
	}
	for id := range seen {
		if n := len(r.managedGrants(id)); n != 1 {
			t.Fatalf("%d grants of the rule", n)
		}
	}
}

// [REQ-160] [REQ-1286] A store that cannot answer is not a refusal: the error keeps the code of the store's failure.
func TestExternalStoreFailureIsNotARefusal(t *testing.T) {
	r := idtNewRig(t)
	r.store.breakWith(kernel.Errorf(kernel.CodeInternal, "disk gone"))
	_, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("k")))
	idtWantCode(t, "store down", err, kernel.CodeInternal)
}

// [REQ-1286] The name of the record of a person is a valid name whatever the user name of the provider is.
func TestExternalNamesAreValidNames(t *testing.T) {
	key := externalKey(exIssuer, exSub)
	for _, username := range []string{"", "김연수", "  ", "Kim Min-Su@Example.test", strings.Repeat("a", 200), "--x--", "a/b\\c\x00d"} {
		name := externalName(username, key)
		if err := checkName(name); err != nil {
			t.Errorf("username %q gave the name %q, which is no name: %v", username, name, err)
		}
	}
	if !strings.HasPrefix(externalName("", key), "oidc-") {
		t.Errorf("no user name should give oidc-<key>")
	}
	if cleanDisplay("\x07Kim\x1b", "x") != "Kim" || cleanDisplay("", " lee ") != "lee" {
		t.Errorf("display names are not cleaned")
	}
}

// exRace is a store where another sign-in of the same person gets in just before the first write of a kind: the write that follows meets a
// record that is there.
type exRace struct {
	Store
	kind string
	once sync.Once
}

func (s *exRace) Put(ctx context.Context, kind, id string, data []byte, expect int64) (int64, error) {
	if kind == s.kind {
		s.once.Do(func() { _, _ = s.Store.Put(ctx, kind, id, data, expect) })
	}
	return s.Store.Put(ctx, kind, id, data, expect)
}

// [REQ-160] [REQ-1286] A sign-in that meets the record another sign-in just made reads it and goes on; one that stopped between the link and the record finishes the job.
func TestExternalSignInMeetsTheWorkOfAnotherSignIn(t *testing.T) {
	for _, kind := range []string{kindExternal, kindSubject} {
		store := &exRace{Store: NewMemoryStore(), kind: kind}
		svc, err := New(Config{Store: store, Clock: kernel.NewManualClock(idtEpoch), Random: idtRandom(), Log: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		got, err := svc.SignInExternal(context.Background(), exLogin(exSub, "kim", exViewer("k")))
		if err != nil || len(got.Roles) != 1 {
			t.Fatalf("a race on %s: %+v, %v", kind, got, err)
		}
		if list, _ := svc.ListPrincipals(context.Background(), access.SubjectPerson); len(list) != 1 {
			t.Fatalf("a race on %s made %d records", kind, len(list))
		}
	}
	// a link without a record: the sign-in stopped between the two writes
	r := idtNewRig(t)
	key := externalKey(exIssuer, exSub)
	name := externalName("kim", key)
	link := externalRec{V: recordVersion, Name: name, Issuer: exIssuer, Subject: exSub}
	if _, err := r.store.Put(r.ctx, kindExternal, key, encode(link), 0); err != nil {
		t.Fatal(err)
	}
	got, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "someone-else-now", exViewer("k")))
	if err != nil || got.ID != name {
		t.Fatalf("a link without a record: %+v, %v", got, err)
	}
}

// [REQ-160] [REQ-1286] Grants of the rules that were made twice are made one, and a revoked or an expired one is made again.
func TestExternalGrantsOfTheRulesAreKeptOnePerRule(t *testing.T) {
	r := idtNewRig(t)
	first, _ := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("k")))
	for range 2 {
		if _, err := r.svc.CreateGrant(r.ctx, ExternalActor, access.GrantRequest{SubjectID: first.ID, Role: access.RoleViewer, Reason: externalReasonPrefix + "k"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(r.managedGrants(first.ID)); n != 3 {
		t.Fatalf("%d grants before", n)
	}
	if _, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("k"))); err != nil {
		t.Fatal(err)
	}
	grants := r.managedGrants(first.ID)
	if len(grants) != 1 {
		t.Fatalf("%d grants of one rule", len(grants))
	}
	if _, err := r.svc.RevokeGrant(r.ctx, idtAdmin, grants[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.SignInExternal(r.ctx, exLogin(exSub, "kim", exViewer("k"))); err != nil || len(r.managedGrants(first.ID)) != 1 {
		t.Fatalf("a grant revoked by hand is made again at the next sign-in: %v", err)
	}
}

// exFail is a store whose n-th call (a read, a write or a scan) fails, as a database that goes away at that moment does.
type exFail struct {
	Store
	n, calls int
	mu       sync.Mutex
}

func (s *exFail) fail() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls++; s.calls == s.n {
		return kernel.Errorf(kernel.CodeInternal, "the store went away")
	}
	return nil
}

func (s *exFail) Get(ctx context.Context, kind, id string) ([]byte, int64, error) {
	if err := s.fail(); err != nil {
		return nil, 0, err
	}
	return s.Store.Get(ctx, kind, id)
}

func (s *exFail) Put(ctx context.Context, kind, id string, data []byte, expect int64) (int64, error) {
	if err := s.fail(); err != nil {
		return 0, err
	}
	return s.Store.Put(ctx, kind, id, data, expect)
}

// [REQ-160] [REQ-1286] A store that fails at any step of a sign-in never gives a subject that the sign-in did not finish making, and the next sign-in finishes it.
func TestExternalStoreFailingAtAnyStepIsAnErrorAndTheNextSignInMendsIt(t *testing.T) {
	for n := 1; n <= 40; n++ {
		inner := NewMemoryStore()
		store := &exFail{Store: inner, n: n}
		svc, err := New(Config{Store: store, Clock: kernel.NewManualClock(idtEpoch), Random: idtRandom(), Log: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		steps := [][]access.Entitlement{{exViewer("a", "prod")}, {exViewer("b"), {Role: access.RoleOperator, MaxGrade: access.GradeOpen, Key: "c"}}, {}}
		for _, es := range steps {
			if _, err := svc.SignInExternal(ctx, exLogin(exSub, "kim", es...)); err != nil && kernel.CodeOf(err) != kernel.CodeInternal {
				t.Fatalf("step %d: %v", n, err)
			}
		}
		// the store is well again: one more sign-in settles what the failed ones left
		store.n = -1
		got, err := svc.SignInExternal(ctx, exLogin(exSub, "kim", exViewer("a", "prod")))
		if err != nil || len(got.Roles) != 1 {
			t.Fatalf("failure at call %d, then: %+v, %v", n, got, err)
		}
		grants, _ := svc.GrantsOf(ctx, got.ID)
		active := 0
		for _, g := range grants {
			if _, ok := managedKey(g); ok && g.Active(idtEpoch) {
				active++
			}
		}
		if active != 1 {
			t.Fatalf("failure at call %d left %d grants of the rule", n, active)
		}
	}
}
