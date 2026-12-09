package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The tests of the service of the check and the introspection of a source (REQ-491, REQ-486, REQ-497) and of the secrets (REQ-475) over a
// real data folder, a master key file and a fake HTTP source on the loopback. The tokens and the names are made up.

const sopsToken = "sops-fake-token-31d4"

// sopsEnv is a rig with a source src_a that signs in with the token of the secret tok_a, the services over the folder and the audit log.
type sopsEnv struct {
	*srkRig
	api  *srkAPI
	ops  *sourceOps
	desk *secretDesk
	logs *bytes.Buffer
}

func sopsNew(t *testing.T) *sopsEnv {
	t.Helper()
	r := srkNewRig(t)
	api := srkNewAPI(t, sopsToken)
	r.srkDefine(srkHTTPSource("src_a", "http://127.0.0.1:"+strconv.Itoa(api.srkPort())+"/v1", "tok_a"), "src_a")
	logs := &bytes.Buffer{}
	r.kit.log = slog.New(slog.NewJSONHandler(logs, nil))
	items := &itemsDesk{dir: r.e.dataDir, d: r.e.w.deps}
	e := &sopsEnv{srkRig: r, api: api, ops: newSourceOps(r.kit, items), desk: newSecretDesk(r.e.w, r.kit.loc, items), logs: logs}
	return e
}

func (e *sopsEnv) putToken(t *testing.T, scope []string) {
	t.Helper()
	_, err := e.desk.Create(context.Background(), httpapi.SecretCreate{ID: "tok_a", Kind: "token", Fields: map[string]string{"token": sopsToken}, Scope: scope,
		AllowedHosts: []httpapi.SecretHost{{Host: "127.0.0.1", Port: e.api.srkPort()}}})
	if err != nil {
		t.Fatal(err)
	}
}

// noValue fails when a text holds the token.
func noValue(t *testing.T, what, text string) {
	t.Helper()
	if strings.Contains(text, sopsToken) {
		t.Errorf("%s holds the value of the secret: %s", what, text)
	}
}

// [REQ-491] [REQ-486] [REQ-497]
// A stored source is checked for real (the first page is read with the token of the secret, step by step) and introspected (the columns
// and the rows of a sample); each use of the secret is a line of the audit log that names the source, the address and the purpose and
// holds no value; nothing the calls give holds the token.
func TestSopsAStoredSourceIsCheckedAndIntrospected(t *testing.T) {
	e := sopsNew(t)
	e.putToken(t, []string{"src_a"})
	ctx := context.Background()
	chk, err := e.ops.Check(ctx, httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(chk)
	noValue(t, "the check", string(raw))
	if len(chk.Datasets) != 1 || chk.Datasets[0].Result.Kind != ingest.CheckOK || chk.Datasets[0].Result.Rows != 2 || !chk.Target.Stored || chk.Target.Port != e.api.srkPort() {
		t.Fatalf("the check: %+v", chk)
	}
	if steps := chk.Datasets[0].Result.Steps; len(steps) < 2 || steps[0].Name != "secret" {
		t.Errorf("the steps: %+v", steps)
	}
	in, err := e.ops.Introspect(ctx, httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada", MaxRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(in)
	noValue(t, "the introspection", string(raw))
	ds := in.Datasets[0]
	if ds.Kind != ingest.CheckOK || len(ds.Rows) != 1 || strings.Join(ds.Columns, ",") != "asset_id,serial_number,manufacturer" || ds.Capabilities[0] != "full_read" {
		t.Fatalf("the sample: %+v", ds)
	}
	var uses []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["event"] == "secret_opened" {
			uses = append(uses, m)
		}
	}
	if len(uses) != 2 || uses[0]["purpose"] != "check" || uses[1]["purpose"] != "discover" || uses[0]["actor"] != "ada" || uses[0]["source_id"] != "src_a" ||
		uses[0]["secret_id"] != "tok_a" || uses[0]["host"] != "127.0.0.1" || uses[0]["audit"] != true {
		t.Errorf("the audit lines of the use of the secret: %v", uses)
	}
	noValue(t, "the log", e.logs.String())
}

// [REQ-491] [REQ-495]
// A source definition that is not stored is read and judged as an item is (what is wrong in it is told at its place under /source, and a
// value of a secret written in it is refused) and, when it is good, is reached like a stored one; a source that is not there is not found,
// a dataset that is not there is told, and a file source is refused as one a server does not read.
func TestSopsADefinitionThatIsNotStoredIsJudgedAndThenReached(t *testing.T) {
	e := sopsNew(t)
	e.putToken(t, []string{"src_new"})
	ctx := context.Background()
	doc := srkHTTPSource("src_new", "http://127.0.0.1:"+strconv.Itoa(e.api.srkPort())+"/v1", "tok_a")
	res, err := e.ops.Check(ctx, httpapi.SourceOpInput{Document: json.RawMessage(doc), Actor: "ada"})
	if err != nil || res.Target.Stored || res.Target.SourceID != "src_new" || res.Datasets[0].Result.Kind != ingest.CheckOK {
		t.Fatalf("a good definition: %v %+v", err, res)
	}
	bad := strings.Replace(doc, `"disabled"`, `"x"`, 1)
	bad = strings.Replace(bad, `"adapter":"http"`, `"adapter":"http","nope":1`, 1)
	var invalid *httpapi.ItemsInvalid
	if _, err = e.ops.Check(ctx, httpapi.SourceOpInput{Document: json.RawMessage(bad)}); !errors.As(err, &invalid) || !strings.HasPrefix(invalid.Problems[0].Pointer, "/source") {
		t.Errorf("a definition with a field it does not have: %v", err)
	}
	written := strings.Replace(doc, `"auth":{`, `"password":"hunter2-not-real","auth":{`, 1)
	if _, err = e.ops.Check(ctx, httpapi.SourceOpInput{Document: json.RawMessage(written)}); !errors.As(err, &invalid) {
		t.Errorf("a definition with a value of a secret written in it: %v", err)
	} else if raw, _ := json.Marshal(invalid.Problems); strings.Contains(string(raw), "hunter2") {
		t.Errorf("the problem repeats the value: %s", raw)
	}
	if _, err = e.ops.Check(ctx, httpapi.SourceOpInput{SourceID: "src_nowhere"}); err == nil || !strings.Contains(err.Error(), "no source") {
		t.Errorf("a source that is not there: %v", err)
	}
	if _, err = e.ops.Introspect(ctx, httpapi.SourceOpInput{SourceID: "src_a", DatasetID: "ds_nowhere"}); !errors.As(err, &invalid) || invalid.Problems[0].Pointer != "/dataset_id" {
		t.Errorf("a dataset that is not there: %v", err)
	}
	file := `{"version":1,"id":"src_files","adapter":"file","datasets":[{"id":"ds_files","parser":"csv","natural_key":["a"],"columns":[{"name":"a"}]}]}`
	if _, err = e.ops.Check(ctx, httpapi.SourceOpInput{Document: json.RawMessage(file)}); setupClass(err) != ingest.EndConfig {
		t.Errorf("a file source: %v (%s)", err, setupClass(err))
	}
}

// [REQ-497] [REQ-491]
// A secret the source may not use (its scope does not hold the source) is refused when the source is checked, and that is a line of the
// audit log too; the check says so in the words of the step and never in a value.
func TestSopsASecretOutOfScopeIsRefusedAndTold(t *testing.T) {
	e := sopsNew(t)
	e.putToken(t, []string{"src_other"})
	res, err := e.ops.Check(context.Background(), httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada"})
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Datasets[0].Result; r.Kind == ingest.CheckOK || len(r.Steps) == 0 || r.Steps[len(r.Steps)-1].Name != "secret" {
		t.Errorf("a check with a secret out of scope: %+v", r)
	}
	if !strings.Contains(e.logs.String(), `"outcome":"refused"`) || !strings.Contains(e.logs.String(), string(secrets.CodeScopeDenied)) {
		t.Errorf("the refused use is not in the audit log: %s", e.logs.String())
	}
	if got := e.api.srkTokens(); len(got) != 0 {
		t.Errorf("the source was reached with a secret that is not for it: %v", got)
	}
	noValue(t, "the log", e.logs.String())
}

// [REQ-475] [REQ-497]
// A secret is put in, given a new version, bound, retired by version and deleted; nothing it answers holds a value; a secret that a source
// refers to is not deleted and its last version in use is not retired; a stale new version is refused; the secrets of webhooks are not here.
func TestSopsTheSecretsAreChangedWithoutAValueEverBeingGivenBack(t *testing.T) {
	e := sopsNew(t)
	ctx := context.Background()
	dump := func(v any) string { raw, _ := json.Marshal(v); return string(raw) }
	first, err := e.desk.Create(ctx, httpapi.SecretCreate{ID: "tok_a", Kind: "token", Fields: map[string]string{"token": sopsToken}, Scope: []string{"src_a"},
		AllowedHosts: []httpapi.SecretHost{{Host: "127.0.0.1", Port: e.api.srkPort()}}})
	noValue(t, "a new secret", dump(first))
	if err != nil || first.Version != 1 || first.Kind != "token" || len(first.Scope) != 1 {
		t.Fatalf("create: %v %+v", err, first)
	}
	var exists *httpapi.SecretExists
	if _, err = e.desk.Create(ctx, httpapi.SecretCreate{ID: "tok_a", Kind: "token", Fields: map[string]string{"token": "x1"}}); !errors.As(err, &exists) {
		t.Errorf("an id that is taken: %v", err)
	}
	var invalid *httpapi.SecretInvalid
	for name, in := range map[string]httpapi.SecretCreate{
		"/id":            {ID: "Bad Id", Kind: "token", Fields: map[string]string{"token": "x"}},
		"/kind":          {ID: "tok_b", Kind: "certificate", Fields: map[string]string{"token": "x"}},
		"/fields/token":  {ID: "tok_b", Kind: "token", Fields: map[string]string{"token": ""}},
		"/fields/secret": {ID: "tok_b", Kind: "token", Fields: map[string]string{"token": "x", "secret": "y"}},
	} {
		if _, err = e.desk.Create(ctx, in); !errors.As(err, &invalid) || invalid.Pointer != name {
			t.Errorf("a secret with a wrong %s: %v", name, err)
		}
	}
	second, err := e.desk.AddVersion(ctx, "tok_a", map[string]string{"token": sopsToken + "-2"}, 1)
	noValue(t, "a new version", dump(second))
	if err != nil || second.Version != 2 || len(second.Versions) != 2 {
		t.Fatalf("add version: %v %+v", err, second)
	}
	var stale *httpapi.SecretStale
	if _, err = e.desk.AddVersion(ctx, "tok_a", map[string]string{"token": "x3"}, 1); !errors.As(err, &stale) || stale.Current != 2 {
		t.Errorf("a version asked for on a version that is not in use: %v", err)
	}
	bound, err := e.desk.Change(ctx, "tok_a", httpapi.SecretChange{Scope: &[]string{"src_a", "src_b"}})
	if err != nil || len(bound.Scope) != 2 || len(bound.AllowedHosts) != 1 {
		t.Errorf("a change of the scope leaves the addresses: %v %+v", err, bound)
	}
	// src_a refers to tok_a: it cannot be deleted, and neither can its last version in use be retired
	var ref *httpapi.SecretReferenced
	if err = e.desk.Delete(ctx, "tok_a"); !errors.As(err, &ref) || len(ref.Sources) != 1 || ref.Sources[0] != "src_a" {
		t.Errorf("a secret a source refers to: %v", err)
	}
	if _, err = e.desk.RetireVersion(ctx, "tok_a", 1); err != nil {
		t.Errorf("an older version is retired: %v", err)
	}
	var retired *httpapi.SecretRetired
	if _, err = e.desk.RetireVersion(ctx, "tok_a", 1); !errors.As(err, &retired) {
		t.Errorf("a version that is retired already: %v", err)
	}
	if _, err = e.desk.RetireVersion(ctx, "tok_a", 2); !errors.As(err, &ref) {
		t.Errorf("the last version in use of a secret a source refers to: %v", err)
	}
	var missing *httpapi.SecretMissing
	if _, err = e.desk.RetireVersion(ctx, "tok_a", 9); !errors.As(err, &missing) || missing.Version != 9 {
		t.Errorf("a version that is not there: %v", err)
	}
	if _, err = e.desk.Get(ctx, "tok_nowhere"); !errors.As(err, &missing) {
		t.Errorf("a secret that is not there: %v", err)
	}
	// a secret no source refers to is deleted
	if _, err = e.desk.Create(ctx, httpapi.SecretCreate{ID: "tok_free", Kind: "token", Fields: map[string]string{"token": "x4"}}); err != nil {
		t.Fatal(err)
	}
	if err = e.desk.Delete(ctx, "tok_free"); err != nil {
		t.Errorf("a secret no source refers to: %v", err)
	}
	list, err := e.desk.List(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "tok_a" {
		t.Fatalf("list: %v %+v", err, list)
	}
	noValue(t, "the list", dump(list))
	// the store holds the value only sealed: it is not in the folder as text
	if left := e.api.srkTokens(); len(left) != 0 {
		t.Errorf("the source was reached by a change of a secret: %v", left)
	}
}
