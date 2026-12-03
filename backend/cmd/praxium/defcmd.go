package main

import (
	"io"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// `praxium definitions ...`: the definition sets as a whole (ADR-0142 decision 19). "model" is about the organization
// properties and "ingest import" about the sources and mappings; a definition set D-n holds all of them, and
// "definitions status" asks a running server which set it holds (ADR-0162).

const definitionsUsage = "usage: praxium definitions status ..."

const definitionsBody = `The definition sets of a data folder: every change of the organization properties, the sources and the mappings
makes a new set D-n, made by a proposal (docs/design-docs/definitions-on-kg.md).
  status    what a running server holds of the definitions, and the set each KG writes with
Run "praxium definitions <command> --help" for the flags.
`

// definitionsHelpEntries are the help entries of these commands.
func definitionsHelpEntries(out map[string]helpEntry) {
	out["definitions"] = helpEntry{usage: definitionsUsage, body: definitionsBody}
	definitionsStatusHelp(out)
}

// runDefinitions is `praxium definitions ...`.
func runDefinitions(args []string, stdout, stderr io.Writer, w wiring) int {
	if len(args) > 0 && args[0] == "status" {
		return runDefinitionsStatus(args[1:], stdout, stderr, w)
	}
	return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "definitions needs status"), "definitions")
}
