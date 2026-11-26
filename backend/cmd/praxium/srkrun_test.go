package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// [REQ-709]
// A run takes every source and mapping of the definition store, compiled together, with the number and hash of the
// definition set; a source and mapping imported later are in the next run's set with another hash. A store with no source
// (none at all, or organization properties only) and a store whose documents do not compile fail the run as config.
func TestSrkARunTakesTheWholeDefinitionSetAndItsHash(t *testing.T) {
	r := srkNewRig(t)
	if _, err := r.kit.beginRun(context.Background(), nil); setupClass(err) != ingest.EndConfig || !strings.Contains(errText(err), "holds no source") {
		t.Fatalf("a folder with no definitions: %v", err)
	}
	if code, out, errOut := modelCmd(t, r.e.w, "apply", "-file", writeModelFile(t, orgModel), "-data-dir", r.e.dataDir); code != exitOK {
		t.Fatalf("apply: %d %s%s", code, out, errOut)
	}
	if _, err := r.kit.beginRun(context.Background(), nil); setupClass(err) != ingest.EndConfig || !strings.Contains(errText(err), "holds no source") {
		t.Fatalf("a folder with organization properties only: %v", err)
	}
	r.srkDefine(srkHTTPSource("src_a", "http://127.0.0.1:1/v1", ""), "src_a")
	first := r.srkBegin()
	no, items := impItems(t, r.e.w, r.e.dataDir)
	st, err := openModelState(r.e.dataDir, true, r.e.w.deps)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.plans) != 1 || first.setNo != no || first.setHash.String() != st.head.Hash || len(first.sources) != 1 || items["source/src_a"].ItemID == "" {
		t.Fatalf("the first run: %d plans, set %d (head %d), hash %s (head %s)", len(first.plans), first.setNo, no, first.setHash, st.head.Hash)
	}
	if first.registry == nil {
		t.Errorf("the run has no model")
	}
	r.srkDefine(impSource("src_b", "ds_servers_b"), "src_b")
	second := r.srkBegin()
	if len(second.plans) != 2 || len(second.sources) != 2 || second.setHash == first.setHash || second.setNo <= first.setNo {
		t.Fatalf("the second run: %d plans, %d sources, set %d", len(second.plans), len(second.sources), second.setNo)
	}
	// a document that another writer stored and that does not compile fails the next run, and nothing else
	impPut(t, r.e.w, r.e.dataDir, definitions.Change{ItemID: items["mapping/src_a"].ItemID, Kind: ingest.ItemKindMapping, Name: "src_a", SchemaVersion: 1,
		Body: json.RawMessage(`{"version":1,"id":"src_a","feeds":[{"id":"f_x","dataset":"ds_nowhere","object_type":"PhysicalServer","creates_objects":true,"basis":"declared","attributes":[{"attribute":"name","column":"asset_id"}]}]}`)})
	_, err = r.kit.beginRun(context.Background(), nil)
	if setupClass(err) != ingest.EndConfig || err == nil || !strings.Contains(err.Error(), "mapping src_a at /feeds/0/dataset") {
		t.Fatalf("a set that does not compile: %v (%s, %T)", err, setupClass(err), err)
	}
	if _, err := second.reader("src_a"); err != nil {
		t.Errorf("a run that started keeps its set: %v", err)
	}
}

// [REQ-710]
// The reader of a source is made once for a run and given again within it, because it holds what the run spent against
// the limits of the whole run; the next run has its own. A file source is refused with its own code, and so is a source
// the set does not have; both are config.
func TestSrkEachRunHasOneReaderForASourceAndAFileSourceIsRefused(t *testing.T) {
	r := srkNewRig(t)
	r.srkDefine(srkHTTPSource("src_a", "http://127.0.0.1:1/v1", ""), "src_a")
	r.srkDefine(impSource("src_files", "ds_files"), "src_files")
	run := r.srkBegin()
	a, err := run.reader("src_a")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := run.reader("src_a"); err != nil || again != a {
		t.Errorf("a second reader of the same source in one run: %v", err)
	}
	if other, err := r.srkBegin().reader("src_a"); err != nil || other == a {
		t.Errorf("the next run has the reader of the first: %v", err)
	}
	_, err = run.reader("src_files")
	if kernel.CodeOf(err) != codeSourceNotOnServer || setupClass(err) != ingest.EndConfig || !strings.Contains(errText(err), "praxium ingest run") {
		t.Errorf("a file source on a server: %v", err)
	}
	if _, err := run.reader("src_none"); setupClass(err) != ingest.EndConfig || kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Errorf("a source the set does not have: %v", err)
	}
	if _, ok := run.readers["src_files"]; ok {
		t.Errorf("a refused source has a reader")
	}
}

// [REQ-709] [REQ-710]
// A run reads the secret store as it is when it starts: a secret put in or rotated after a run started is used by the next
// one. The key is checked when the reader of a source that signs in is made: a key file that is not there, and a key that
// is not the one the secrets were sealed by, fail the run as config with a sentence that names no value; a key is never
// made. A secret whose scope or addresses do not take the source is not opened.
func TestSrkEachRunReadsTheSecretsAsTheyAreAndTheKeyMustFit(t *testing.T) {
	api := srkNewAPI(t, srkTok1)
	r := srkNewRig(t)
	host := "127.0.0.1:" + strconv.Itoa(api.srkPort())
	r.srkDefine(srkHTTPSource("src_api", "http://"+host+"/v1", "sec_api"), "src_api")
	r.srkPutToken("sec_api", "src_api", host, srkTok1)
	if rows, err := srkRead(t, r.srkBegin(), "src_api"); err != nil || rows != 2 {
		t.Fatalf("the first run: %d rows, %v", rows, err)
	}
	before := r.srkBegin()
	api.srkExpect(srkTok2)
	r.e.secOk(srkTok2+"\n", "rotate", "sec_api", "-data-dir", r.e.dataDir, "-secrets-key-file", r.keyFile)
	if _, err := srkRead(t, before, "src_api"); err == nil {
		t.Errorf("a run that started before the rotation took the new token")
	}
	if rows, err := srkRead(t, r.srkBegin(), "src_api"); err != nil || rows != 2 {
		t.Fatalf("the run after the rotation: %d rows, %v", rows, err)
	}
	if got := api.srkTokens(); got[len(got)-1] != "Bearer "+srkTok2 {
		t.Errorf("the last request carried another token")
	}
	// the key file is gone: config, no key made
	key, err := os.ReadFile(r.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.keyFile); err != nil {
		t.Fatal(err)
	}
	_, err = r.srkBegin().reader("src_api")
	if setupClass(err) != ingest.EndConfig || kernel.CodeOf(err) != secrets.CodeMasterKeyMissing || !strings.Contains(errText(err), r.keyFile) {
		t.Errorf("no key file: %v", err)
	}
	if _, serr := os.Stat(r.keyFile); serr == nil {
		t.Errorf("a key was made")
	}
	srkNoValue(t, errText(err), srkTok1, srkTok2, string(key))
	// another key: config, with the two key ids only
	r.e.secOk("", "keygen", "-secrets-key-file", r.keyFile)
	_, err = r.srkBegin().reader("src_api")
	if setupClass(err) != ingest.EndConfig || kernel.CodeOf(err) != secrets.CodeMasterKeyMismatch {
		t.Errorf("another key: %v", err)
	}
	srkNoValue(t, errText(err), srkTok1, srkTok2, string(key))
	secAssertAbsent(t, r.e.outputs, []string{srkTok1, srkTok2})
}

// [REQ-710]
// A secret is opened only for a source its scope names and an address it allows: otherwise the read is refused and
// nothing of the value is in the error or reaches the source.
func TestSrkASecretOfAnotherScopeOrHostIsNotOpened(t *testing.T) {
	api := srkNewAPI(t, srkTok1)
	host := "127.0.0.1:" + strconv.Itoa(api.srkPort())
	for _, c := range []struct {
		name, scope, host string
		code              kernel.Code
	}{
		{"another source", "src_other", host, secrets.CodeScopeDenied},
		{"another address", "src_api", "127.0.0.1:1", secrets.CodeAddressDenied},
	} {
		r := srkNewRig(t)
		r.srkDefine(srkHTTPSource("src_api", "http://"+host+"/v1", "sec_api"), "src_api")
		r.srkPutToken("sec_api", c.scope, c.host, srkTok1)
		_, err := srkRead(t, r.srkBegin(), "src_api")
		var se *ingest.SourceError
		if !errors.As(err, &se) || se.Kind != ingest.SrcSecretUnusable || se.Class != ingest.CheckConfig || kernel.CodeOf(err) != c.code {
			t.Errorf("%s: %v (%s)", c.name, err, kernel.CodeOf(err))
		}
		srkNoValue(t, errText(err), srkTok1)
	}
	for _, got := range api.srkTokens() {
		if strings.Contains(got, srkTok1) {
			t.Errorf("the source was sent the token")
		}
	}
}
