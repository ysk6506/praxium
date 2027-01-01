package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// hkKeeper is the record of the generation of the key of the KGs, in memory.
type hkKeeper struct {
	state map[graph.KGID]graph.HashKeyState
}

func (k *hkKeeper) HashKeyOf(_ context.Context, kg graph.KGID) (graph.HashKeyState, error) {
	if s, ok := k.state[kg]; ok {
		return s, nil
	}
	return graph.HashKeyState{Gen: graph.HashKeyLegacy}, nil
}

func (k *hkKeeper) StartHashKey(ctx context.Context, kg graph.KGID) (graph.HashKeyState, error) {
	if _, ok := k.state[kg]; !ok {
		k.state[kg] = graph.HashKeyState{Gen: graph.HashKeyInstall}
	}
	return k.HashKeyOf(ctx, kg)
}

func (k *hkKeeper) MoveHashKey(_ context.Context, kg graph.KGID, from int64) error {
	k.state[kg] = graph.HashKeyState{Gen: graph.HashKeyInstall, FromSeq: from}
	return nil
}

type hkHeads struct{ applied int64 }

func (h hkHeads) Head(context.Context, graph.KGID) (graph.Head, error) {
	return graph.Head{AppliedSeq: h.applied}, nil
}

type hkRig struct {
	keeper *hkKeeper
	keys   *hashKeys
	dir    string
	log    *bytes.Buffer
	kg     graph.KGID
}

func newHKRig(t *testing.T, applied int64) *hkRig {
	t.Helper()
	dir := t.TempDir()
	kg, err := kernel.ParseID[graph.KGKind]("kg_hk1")
	if err != nil {
		t.Fatal(err)
	}
	r := &hkRig{keeper: &hkKeeper{state: map[graph.KGID]graph.HashKeyState{}}, dir: dir, log: &bytes.Buffer{}, kg: kg}
	r.keys = &hashKeys{keeper: r.keeper, heads: hkHeads{applied: applied}, bytes: kernel.NewSeededBytes(3), log: slog.New(slog.NewTextHandler(r.log, nil)),
		place: hashKeyPlace{configDir: func() (string, error) { return dir, nil }, token: func(context.Context) (string, error) { return "0123456789ab", nil }}}
	return r
}

func (r *hkRig) file() string {
	return filepath.Join(r.dir, "praxium", "keys", "0123456789ab"+hashKeyFileSuffix)
}

// keyText is the key of the file as it is written in it, for the tests that look for it in what is shown.
func (r *hkRig) keyText(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(r.file())
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ Key string }
	if err := json.Unmarshal(raw, &f); err != nil || f.Key == "" {
		t.Fatalf("the key file has no key: %v", err)
	}
	return f.Key
}

func hashOf(t *testing.T, p graph.KeyProvider, kg graph.KGID, v string) kernel.Hash {
	t.Helper()
	h, err := p.KeyedHash(kg, []byte(v))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// [REQ-1601] [REQ-1602]
func TestANewKGIsHashedWithTheKeyOfTheInstallationAndTheKeyFileIsMadeOnceForOwnerOnly(t *testing.T) {
	r := newHKRig(t, 0)
	ctx := context.Background()
	p, err := r.keys.For(ctx, r.kg)
	if err != nil {
		t.Fatal(err)
	}
	if st := r.keeper.state[r.kg]; st.Gen != graph.HashKeyInstall {
		t.Fatalf("a new KG has the generation %d", st.Gen)
	}
	info, err := os.Stat(r.file())
	if err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the key file: %v %v", info, err)
	}
	if hashOf(t, p, r.kg, "value") == hashOf(t, graph.NewLegacyKeyProvider(), r.kg, "value") {
		t.Errorf("the key of the installation gives what the public key gives: a guess could be checked")
	}
	first := r.keyText(t)
	// another program that starts later reads the key it finds, and no other is made
	later := newHKRig(t, 0)
	later.dir = r.dir
	later.keys.place.configDir = func() (string, error) { return r.dir, nil }
	later.keeper.state[later.kg] = graph.HashKeyState{Gen: graph.HashKeyInstall}
	p2, err := later.keys.For(ctx, later.kg)
	if err != nil || r.keyText(t) != first || hashOf(t, p2, r.kg, "value") != hashOf(t, p, r.kg, "value") {
		t.Errorf("a second program does not hash as the first: %v", err)
	}
	other := newHKRig(t, 0)
	other.keys.bytes = kernel.NewSeededBytes(4)
	pOther, err := other.keys.For(ctx, other.kg)
	if err != nil || hashOf(t, pOther, r.kg, "value") == hashOf(t, p, r.kg, "value") {
		t.Errorf("two installations hash alike: %v", err)
	}
}

// [REQ-1602]
func TestAnUpgradeChangesNoHashOfAKGThatHasRows(t *testing.T) {
	r := newHKRig(t, 17)
	p, err := r.keys.For(context.Background(), r.kg)
	if err != nil {
		t.Fatal(err)
	}
	if st := r.keeper.state[r.kg]; st.Gen != 0 {
		t.Errorf("a KG with rows was given a generation: %+v", st)
	}
	if _, err := os.Stat(r.file()); err == nil {
		t.Errorf("a key file was made for a KG that keeps the fixed key")
	}
	for _, v := range []string{"", "value", "프락시움"} {
		if hashOf(t, p, r.kg, v) != hashOf(t, graph.NewTestKeyProvider("praxium-ingest"), r.kg, v) {
			t.Fatalf("the hash of %q changed with the upgrade: a run would see a change that is none", v)
		}
	}
	if _, err := r.keys.For(context.Background(), r.kg); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(r.log.String(), "praxium ingest rekey"); n != 1 || !strings.Contains(r.log.String(), r.kg.String()) {
		t.Errorf("the KG that should move is told %d times: %s", n, r.log.String())
	}
}

// [REQ-1601] [REQ-1604]
func TestAKGOfTheNewGenerationWithoutItsKeyFileIsRefusedAndNoNewKeyIsMade(t *testing.T) {
	r := newHKRig(t, 40)
	r.keeper.state[r.kg] = graph.HashKeyState{Gen: graph.HashKeyInstall}
	_, err := r.keys.For(context.Background(), r.kg)
	if kernel.CodeOf(err) != secrets.CodeHashKeyMissing {
		t.Fatalf("a missing key file: %v", err)
	}
	for _, want := range []string{r.file(), "-hash-key-file", "every confidential value anew"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message lacks %q: %v", want, err)
		}
	}
	if _, err := os.Stat(r.file()); err == nil {
		t.Errorf("a new key was made over the hashes the old one made")
	}
}

// [REQ-1601]
func TestAKeyFileOthersCanReadOrThatIsNotAHashKeyIsRefusedWithoutShowingTheKey(t *testing.T) {
	r := newHKRig(t, 0)
	if _, err := r.keys.For(context.Background(), r.kg); err != nil {
		t.Fatal(err)
	}
	key := r.keyText(t)
	for name, prepare := range map[string]func(){
		"readable by others": func() { _ = os.Chmod(r.file(), 0o644) },
		"a master key file": func() {
			_ = os.Chmod(r.file(), 0o600)
			_ = os.WriteFile(r.file(), secrets.GenerateMasterKey(kernel.NewSeededBytes(1)).Encode(), 0o600)
		},
		"damaged": func() { _ = os.WriteFile(r.file(), []byte(`{"format":"praxium-hash-key","key":"`+key+`"`), 0o600) },
	} {
		prepare()
		fresh := newHKRig(t, 0)
		fresh.dir = r.dir
		fresh.keys.place.configDir = func() (string, error) { return r.dir, nil }
		fresh.keeper.state[fresh.kg] = graph.HashKeyState{Gen: graph.HashKeyInstall}
		_, err := fresh.keys.For(context.Background(), fresh.kg)
		if err == nil {
			t.Errorf("%s: the key file was taken", name)
			continue
		}
		if strings.Contains(err.Error(), key) || strings.Contains(fmt.Sprintf("%+v", err), key) {
			t.Errorf("%s: the key is in the error: %v", name, err)
		}
	}
}

// [REQ-1600]
func TestTheKeyOfTheInstallationIsInNoLogOrTextOfTheKeyProvider(t *testing.T) {
	r := newHKRig(t, 0)
	p, err := r.keys.For(context.Background(), r.kg)
	if err != nil {
		t.Fatal(err)
	}
	key := r.keyText(t)
	r.keys.log.Info("provider", "provider", p, "keys", r.keys)
	for _, shown := range []string{fmt.Sprintf("%v|%+v|%#v|%s", p, p, p, p), r.log.String()} {
		if strings.Contains(shown, key) {
			t.Errorf("the key is in %q", shown)
		}
	}
	if _, ok := p.(installKeys); !ok {
		t.Fatalf("the provider is %T", p)
	}
}

type hkLister struct{ kgs []graph.KG }

func (l hkLister) ListKGs(context.Context) ([]graph.KG, error) { return l.kgs, nil }

// A server that starts says in one line which KGs that have rows are still hashed with the fixed key and what to do; a KG that was moved, and a KG
// with no row, are not in it, and nothing is said when there is none.
//
// [REQ-1601] [REQ-1605]
func TestAServerThatStartsNamesTheKGsStillHashedWithTheFixedKey(t *testing.T) {
	r := newHKRig(t, 5)
	r.keys.kgs = hkLister{kgs: []graph.KG{{ID: r.kg, Name: "main"}}}
	r.keys.tellLegacyKGs(context.Background())
	out := r.log.String()
	for _, want := range []string{"level=WARN", "main", "praxium ingest rekey", "stop their runs"} {
		if !strings.Contains(out, want) {
			t.Errorf("the line lacks %q: %s", want, out)
		}
	}
	if strings.Count(out, "\n") != 1 {
		t.Errorf("more than one line: %s", out)
	}
	r.log.Reset()
	r.keeper.state[r.kg] = graph.HashKeyState{Gen: graph.HashKeyInstall}
	r.keys.tellLegacyKGs(context.Background())
	if r.log.Len() != 0 {
		t.Errorf("a KG that was moved is told: %s", r.log.String())
	}
	empty := newHKRig(t, 0)
	empty.keys.kgs = hkLister{kgs: []graph.KG{{ID: empty.kg, Name: "main"}}}
	empty.keys.tellLegacyKGs(context.Background())
	if empty.log.Len() != 0 {
		t.Errorf("a KG with no row is told: %s", empty.log.String())
	}
}
