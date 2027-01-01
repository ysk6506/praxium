package main

import (
	"fmt"
	"os"
	"testing"
)

// testHome is the temporary folder that every variable naming the configuration folder points at while the tests run (TestMain).
var testHome string

// TestMain gives the tests a configuration folder of their own: `ingest run` makes the hash key file of the installation in it (ADR-0244), and
// a test must not leave one in the folder of the person who runs the tests. It does so once for the whole run, so that no test has to set the
// variable itself (t.Setenv), which a test that runs beside the others cannot do (ADR-0257). HOME is left as it is: the tools the tests start
// (go, git) keep their caches and settings under it, and the release build of a test would compile the whole program again in an empty cache.
//
// The tests that run beside the others rely on this (REQ-1940).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "praxium-config-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	testHome = dir
	for _, name := range []string{"XDG_CONFIG_HOME", "AppData"} {
		if err = os.Setenv(name, dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
