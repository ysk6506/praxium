package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// [REQ-1601]
// keygen -hash-key-file makes the hash key file of the installation: a file only its owner reads, which the server and praxium ingest rekey read
// (readHashKey) and which is no master key; it is never made over a file that is there, and no output holds the key. This is how an
// operator makes the file that the secret of the Kubernetes install holds (ADR-0248).
func TestSklKeygenMakesTheHashKeyFileOfTheInstallation(t *testing.T) {
	secSkipWithoutModes(t)
	e := newSecEnv(t)
	path := filepath.Join(t.TempDir(), "keys", "hash.key")
	out := e.secOk("", "keygen", "-hash-key-file", path)
	key, err := readHashKey(path)
	if err != nil || !key.IsHashKey() || !strings.Contains(out, "made the hash key file "+path) || !strings.Contains(out, "key id "+key.ID()) {
		t.Fatalf("keygen -hash-key-file: %v %s", err, out)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the key file is not for its owner only: %v", info)
	}
	raw, _ := os.ReadFile(path)
	if _, err := secrets.ParseMasterKey(raw); err == nil {
		t.Errorf("the hash key file is read as a master key")
	}
	before := string(raw)
	if msg := e.secFails(exitFailure, "", "keygen", "-hash-key-file", path); !strings.Contains(msg, "is there already") {
		t.Errorf("a second keygen says: %s", msg)
	}
	if after, _ := os.ReadFile(path); string(after) != before {
		t.Errorf("the key file changed")
	}
	other := filepath.Join(t.TempDir(), "other.key")
	var view struct {
		KeyFile string `json:"key_file"`
		KeyID   string `json:"key_id"`
		Kind    string `json:"kind"`
	}
	if err := json.Unmarshal([]byte(e.secOk("", "keygen", "-hash-key-file", other, "--json")), &view); err != nil || view.KeyFile != other || view.Kind != "hash" || view.KeyID == key.ID() {
		t.Errorf("keygen --json: %+v %v", view, err)
	}
	secAssertAbsent(t, e.outputs, secKeyNeedles(t, path))
	secAssertAbsent(t, e.outputs, secKeyNeedles(t, other))
}

// [REQ-1601]
// keygen makes one of the two keys: giving none or both is a mistake of the command line, and the help shows both.
func TestSklKeygenTakesTheMasterKeyOrTheHashKeyNotBoth(t *testing.T) {
	e := newSecEnv(t)
	dir := t.TempDir()
	both := []string{"keygen", "-secrets-key-file", filepath.Join(dir, "m.key"), "-hash-key-file", filepath.Join(dir, "h.key")}
	for _, args := range [][]string{both, {"keygen", "-hash-key-file", " "}, {"keygen", "-hash-key-file", "h.key", "extra"}} {
		if msg := e.secFails(exitUsage, "", args...); !strings.Contains(msg, secretKeygenUsage) {
			t.Errorf("%v: %s", args, msg)
		}
	}
	for _, name := range []string{"m.key", "h.key"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s was made by a command that is wrong", name)
		}
	}
	if code, out, _ := e.secRun("", "keygen", "--help"); code != exitOK || !strings.Contains(out, "-hash-key-file") {
		t.Errorf("the help does not tell the hash key: %d %s", code, out)
	}
}
