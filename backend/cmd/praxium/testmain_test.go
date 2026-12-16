package main

import (
	"fmt"
	"os"
	"testing"
)

// TestMain gives the tests a configuration folder of their own: `ingest run` makes the hash key file of the installation in it (ADR-0244), and
// a test must not leave one in the folder of the person who runs the tests.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "praxium-config-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err = os.Setenv("XDG_CONFIG_HOME", dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
