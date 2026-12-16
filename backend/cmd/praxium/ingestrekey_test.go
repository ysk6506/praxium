package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// irkRig is the rig of the tests of `ingest run`, with a folder of its own for the key file of the installation.
func irkRig(t *testing.T) (*irpRig, string) {
	t.Helper()
	r := irpNew(t)
	cfg := t.TempDir()
	r.d.configDir = func() (string, error) { return cfg, nil }
	return r, filepath.Join(cfg, "praxium", "keys")
}

func irkSQL(t *testing.T, r *irpRig, query string) {
	t.Helper()
	dsn, err := os.ReadFile(r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("postgres", strings.TrimSpace(string(dsn)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(context.Background(), query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// A KG that a version before the generation made (no row of a generation) is read again without a change, then moved to the key of the
// installation by `ingest rekey`, and a run after the move changes nothing either. A KG that has the new generation is told so.
//
// [REQ-1601] [REQ-1603]
func TestIrkAKGOfTheFirstGenerationIsMovedByRekeyAndNoRunSeesAChange(t *testing.T) {
	r, keys := irkRig(t)
	code, out, errOut := r.irpExec(r.irpArgs()...)
	if code != exitOK {
		t.Fatalf("first run, code %d: %s\n%s", code, errOut, out)
	}
	if files, _ := os.ReadDir(keys); len(files) != 1 || !strings.HasSuffix(files[0].Name(), ".hash.key") {
		t.Fatalf("the key file of a new KG is not made once: %v", files)
	}
	// the state an upgrade leaves a KG in: no row of a generation
	irkSQL(t, r, `DELETE FROM kg_hash_key`)
	if code, out, errOut = r.irpExec(r.irpArgs()...); code != exitOK {
		t.Fatalf("run on the first generation, code %d: %s\n%s", code, errOut, out)
	}
	irpHas(t, "a run on the first generation", out, "diff rows=0 ")
	var rOut, rErr bytes.Buffer
	if code = execute([]string{"ingest", "rekey", "-store-dsn-file", r.dsn}, &rOut, &rErr, r.d); code != exitOK {
		t.Fatalf("rekey, code %d: %s\n%s", code, rErr.String(), rOut.String())
	}
	irpHas(t, "rekey", rOut.String(), "moved the KG main to the hash key of the installation")
	if code, out, errOut = r.irpExec(r.irpArgs()...); code != exitOK {
		t.Fatalf("run after the move, code %d: %s\n%s", code, errOut, out)
	}
	irpHas(t, "a run after the move", out, "diff rows=0 ")
	rOut.Reset()
	if code = execute([]string{"ingest", "rekey", "-store-dsn-file", r.dsn}, &rOut, &rErr, r.d); code != exitOK {
		t.Fatalf("second rekey, code %d: %s", code, rErr.String())
	}
	irpHas(t, "a second rekey", rOut.String(), "hashed with the hash key of the installation already")
}
