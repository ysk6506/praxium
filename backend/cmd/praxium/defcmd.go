package main

import (
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// `praxium definitions ...`: the definition sets as a whole (ADR-0142 decision 19, ADR-0163). "model" is about the
// organization properties and "ingest import" about the sources and mappings; a definition set D-n holds all of them,
// and these commands list the sets and bring an earlier one back. "definitions status" asks a running server which
// set it holds (ADR-0162).

const definitionsUsage = "usage: praxium definitions history|revert|status ..."

const definitionsBody = `The definition sets of a data folder: every change of the organization properties, the sources and the mappings
makes a new set D-n, made by a proposal (docs/design-docs/definitions-on-kg.md).
  history   the definition sets, newest first: number, hash, origin, proposal, who made it and the message
  revert    make a new set with the content of an earlier one (D-N); nothing is rewound and no set is deleted
  status    what a running server holds of the definitions, and the set each KG writes with
Run "praxium definitions <command> --help" for the flags.
`

const (
	definitionsHistoryUsage = "usage: praxium definitions history -data-dir <folder> [-limit N] [--json]"
	definitionsRevertUsage  = "usage: praxium definitions revert -to D-N -data-dir <folder> [-scope all|org] [-dry-run] [-m <message>] [-solo-approval=false] [--json]"
)

const definitionsHistoryBody = `Lists the definition sets, newest first: D-N, when, the hash (first 8 characters), the origin (change, import,
restore, bootstrap), the proposal that made it, who made it, the message, and for a revert the set it brought back.
Takes no lock, so it also works while a server has the folder open.
Exit codes: 0 listed; 1 the folder cannot be read; 2 the command line is wrong.

example:
  praxium definitions history -data-dir data
`

const definitionsRevertBody = `Makes a new definition set with the content of D-N, by a proposal of the origin restore: the head moves on to
D-(head+1), and every set stays as it was. With -scope all (the default) the sources and the mappings go back to the
revisions D-N has. The organization properties are adjusted, because a property that was used keeps its values:
  - a property D-N did not have is removed when no mapping of any set ever used it, else kept and marked deprecated
  - a property whose way back is a breaking change (enum values removed, a lower sensitivity, a name without the
    other as an alias) keeps what the head has, and the output says so
  - a property D-N had that was removed since comes back with its id and number, unless another property of the
    head has its name now (that one stays)
A mapping D-N has that uses a property the head deprecated and keeps deprecated is refused, with the property: bring
the property back first (praxium model apply with status active). -scope org brings back the organization properties
alone and leaves the sources and the mappings as the head has them. Reverting the revert (D-N is then the set before
the revert) gives back the same content, so the same hash.
-dry-run stores nothing, takes no lock and prints what would change. The folder must not be open in another
praxium (a server, local or an ingest run), as for model apply.
Exit codes: 0 stored, or nothing to change; 1 refused or failed (a dry run that would be refused too); 2 the command
line is wrong.

examples:
  praxium definitions revert -to D-3 -data-dir data -dry-run
  praxium definitions revert -to D-3 -data-dir data -m "the department was added by mistake"
`

// The scopes of a revert.
const (
	revertScopeAll = "all"
	revertScopeOrg = "org"
)

// definitionsFlags is what the command line of a definitions command says.
type definitionsFlags struct {
	dataDir, message, scope, to string
	setNo                       int64
	limit                       int
	asJSON, dryRun              bool
	// review is -solo-approval=false: the proposal of the revert waits for the approval of another party.
	review bool
}

func newDefinitionsFlags(command string, f *definitionsFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("definitions "+command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.dataDir, "data-dir", "", "the data folder that holds the definitions (definitions.json)")
	switch command {
	case "history":
		fs.IntVar(&f.limit, "limit", 20, "the most sets to list")
	case "revert":
		fs.StringVar(&f.to, "to", "", "the definition set whose content comes back, as D-N or N")
		fs.StringVar(&f.scope, "scope", revertScopeAll, "what comes back: all (organization properties, sources and mappings) or org (the organization properties alone)")
		fs.BoolVar(&f.dryRun, "dry-run", false, "store nothing and print what would change")
		fs.StringVar(&f.message, "m", "", "the message of this change, kept in the history")
		soloApprovalFlag(fs, &f.review)
	}
	fs.BoolVar(&f.asJSON, "json", false, "print JSON instead of text")
	return fs
}

// definitionsHelpEntries are the help entries of these commands.
func definitionsHelpEntries(out map[string]helpEntry) {
	entry := func(command, usage, body string) {
		out["definitions "+command] = helpEntry{usage: usage, body: body, flags: func() *flag.FlagSet { return newDefinitionsFlags(command, &definitionsFlags{}) }}
	}
	out["definitions"] = helpEntry{usage: definitionsUsage, body: definitionsBody}
	entry("history", definitionsHistoryUsage, definitionsHistoryBody)
	entry("revert", definitionsRevertUsage, definitionsRevertBody)
	definitionsStatusHelp(out)
}

func parseDefinitions(command string, args []string) (definitionsFlags, error) {
	var f definitionsFlags
	fs := newDefinitionsFlags(command, &f)
	if err := fs.Parse(args); err != nil {
		return f, flagProblem(err)
	}
	if fs.NArg() > 0 {
		return f, kernel.Errorf(kernel.CodeInvalidValue, "unexpected argument %q", fs.Arg(0))
	}
	if f.dataDir == "" {
		return f, kernel.Errorf(kernel.CodeInvalidValue, "definitions %s needs -data-dir <folder>: the folder that holds the definitions", command)
	}
	if f.limit < 0 {
		return f, kernel.Errorf(kernel.CodeInvalidValue, "-limit wants a number from 1")
	}
	if command != "revert" {
		return f, nil
	}
	no, err := strconv.ParseInt(strings.TrimPrefix(f.to, "D-"), 10, 64)
	if f.to == "" || err != nil || no < 1 {
		return f, kernel.Errorf(kernel.CodeInvalidValue, "definitions revert needs -to D-N: the definition set to bring back (praxium definitions history lists them)")
	}
	f.setNo = no
	if f.scope != revertScopeAll && f.scope != revertScopeOrg {
		return f, kernel.Errorf(kernel.CodeInvalidValue, "unknown -scope %q: all or org", f.scope)
	}
	return f, nil
}

// runDefinitions is `praxium definitions ...`.
func runDefinitions(args []string, stdout, stderr io.Writer, w wiring) int {
	if len(args) > 0 && args[0] == "status" {
		return runDefinitionsStatus(args[1:], stdout, stderr, w)
	}
	if len(args) == 0 || (args[0] != "history" && args[0] != "revert") {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "definitions needs history, revert or status"), "definitions")
	}
	command := args[0]
	f, err := parseDefinitions(command, args[1:])
	if err != nil {
		return usageFail(stderr, err, "definitions "+command)
	}
	if command == "history" {
		err = definitionsHistory(f, stdout, w)
	} else {
		err = definitionsRevert(f, stdout, w)
	}
	if err != nil {
		fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		return exitFailure
	}
	return exitOK
}
