package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/cli"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The commands that ask a running server about the definitions it holds (ADR-0162): praxium definitions status, and the -endpoint of the
// commands that change the definitions (model apply, ingest import), which ask the server to follow what they merged.

const definitionsUsage = "usage: praxium definitions status [--endpoint URL] [--token TOKEN] [--config FILE] [--json]"

const definitionsStatusBody = `Asks a running server what it holds of the definitions: the definition set it holds, the head of the definitions it read
last and why it does not hold it when it does not, and for each KG the set it writes with, the change number it writes with
it from and where it stands (followed; follow_pending: it moves once its lease is free and no run of another set is at work
on it; server_behind; and the reasons a KG does not open). A server with -store postgres and -store-data-dir follows the
head every -definitions-poll and when it is asked to (praxium model apply or ingest import with -endpoint). Any role that
reads may ask.

example:
  praxium definitions status --endpoint http://127.0.0.1:8080 --token $TOKEN
`

// serverFlags are the flags with which a command asks a running server (the global flags of the commands that ask one, by the same names).
type serverFlags struct {
	endpoint, token, config string
	asJSON                  bool
}

// addReloadFlags are the flags of a command that changes the definitions and may ask a server to follow them.
func addReloadFlags(fs *flag.FlagSet, f *serverFlags) {
	fs.StringVar(&f.endpoint, "endpoint", "", "a running server that follows these definitions: after the merge it is asked to follow them now "+
		"(POST /v1/definitions:reload, the role operator) and what it holds is said")
	fs.StringVar(&f.token, "token", "", "with -endpoint, the access token (environment PRAXIUM_TOKEN)")
	fs.StringVar(&f.config, "config", "", `with -endpoint, a JSON file {"endpoint": "...", "token": "..."} (environment PRAXIUM_CONFIG)`)
}

func definitionsHelpEntries(out map[string]helpEntry) {
	flags := func() *flag.FlagSet { return newDefinitionsFlags(&serverFlags{}) }
	out["definitions"] = helpEntry{usage: definitionsUsage, body: definitionsStatusBody, flags: flags}
	out["definitions status"] = out["definitions"]
}

func newDefinitionsFlags(f *serverFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("definitions status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.endpoint, "endpoint", "", "the server (default http://127.0.0.1:8080; environment PRAXIUM_ENDPOINT)")
	fs.StringVar(&f.token, "token", "", "the access token (environment PRAXIUM_TOKEN)")
	fs.StringVar(&f.config, "config", "", `a JSON file {"endpoint": "...", "token": "..."} (environment PRAXIUM_CONFIG)`)
	fs.BoolVar(&f.asJSON, "json", false, "print JSON instead of text")
	return fs
}

// runDefinitions is `praxium definitions status`.
func runDefinitions(args []string, stdout, stderr io.Writer, w wiring) int {
	if len(args) == 0 || args[0] != "status" {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "definitions needs status"), "definitions")
	}
	var f serverFlags
	fs := newDefinitionsFlags(&f)
	if err := fs.Parse(args[1:]); err != nil {
		return usageFail(stderr, flagProblem(err), "definitions status")
	}
	if fs.NArg() > 0 {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "unexpected argument %q", fs.Arg(0)), "definitions status")
	}
	st, raw, err := askDefinitions(w, f, false)
	if err != nil {
		fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		return cli.ExitCode(err)
	}
	if f.asJSON {
		_, err = fmt.Fprintln(stdout, string(raw))
	} else {
		printDefinitions(stdout, st)
	}
	if err != nil {
		return exitFailure
	}
	return exitOK
}

// askReload asks the server of -endpoint to follow the definitions now, after a command merged them, and says what it holds then (quiet:
// says nothing, for a command that prints JSON). No -endpoint asks nothing. A server that could not be asked, or that keeps another set,
// is an error: the definitions are stored all the same, and the server follows them within its period.
func askReload(out io.Writer, w wiring, f serverFlags, quiet bool) error {
	if f.endpoint == "" {
		return nil
	}
	st, _, err := askDefinitions(w, f, true)
	if err != nil {
		return kernel.Wrap(kernel.CodeOf(err), err, "the definitions are stored, but the server could not be asked to follow them; it follows them within its "+
			"-definitions-poll, and praxium definitions status says what it holds")
	}
	if !quiet {
		printDefinitions(out, st)
	}
	if st.Failure != nil {
		return kernel.Errorf(kernel.CodeConflict, "the definitions are stored, and the server keeps D-%d (%s: %s)", st.Held.SetNo, st.Failure.Code, st.Failure.Message)
	}
	return nil
}

// definitionsAnswer is the data of the answer of the routes of the definitions a server holds.
type definitionsAnswer struct {
	Store   string         `json:"definition_store"`
	Held    definitionSet  `json:"held"`
	Head    *definitionSet `json:"head"`
	Failure *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"failure"`
	KGs []struct {
		KG      string  `json:"kg"`
		Name    string  `json:"name"`
		SetNo   int64   `json:"applied_set_no"`
		FromSeq int64   `json:"from_seq"`
		State   string  `json:"state"`
		Reason  *string `json:"reason"`
	} `json:"kgs"`
}

type definitionSet struct {
	SetNo   int64  `json:"set_no"`
	SetHash string `json:"set_hash"`
}

// askDefinitions asks the server for what it holds: the status, or (reload) a following first.
func askDefinitions(w wiring, f serverFlags, reload bool) (definitionsAnswer, json.RawMessage, error) {
	s, err := cli.Resolve(f.endpoint, f.token, f.config, w.env)
	if err != nil {
		return definitionsAnswer{}, nil, err
	}
	client := cli.NewClient(s, w.client)
	var env *cli.Envelope
	if reload {
		env, err = client.Change(context.Background(), "/v1/definitions:reload", struct{}{})
	} else {
		env, err = client.Get(context.Background(), "/v1/definitions-status", nil)
	}
	if err != nil {
		return definitionsAnswer{}, nil, err
	}
	var st definitionsAnswer
	if err := json.Unmarshal(env.Data, &st); err != nil {
		return definitionsAnswer{}, nil, kernel.Wrap(kernel.CodeInternal, err, "the answer of the server is not what this program reads")
	}
	return st, env.Data, nil
}

// printDefinitions says what a server holds, a line for the server and one for each KG.
func printDefinitions(out io.Writer, st definitionsAnswer) {
	line := fmt.Sprintf("the server holds D-%d (%s)", st.Held.SetNo, short(st.Held.SetHash))
	switch {
	case st.Store == "none":
		line += "; it reads no definitions and has nothing to follow"
	case st.Failure != nil && st.Head != nil:
		line += fmt.Sprintf("; it read D-%d and keeps the set it holds (%s: %s)", st.Head.SetNo, st.Failure.Code, st.Failure.Message)
	case st.Failure != nil:
		line += fmt.Sprintf("; the head cannot be used (%s: %s)", st.Failure.Code, st.Failure.Message)
	default:
		line += ", the head of the definitions"
	}
	fmt.Fprintln(out, line)
	for _, k := range st.KGs {
		text := fmt.Sprintf("KG %s writes with D-%d", k.Name, k.SetNo)
		if k.FromSeq > 0 {
			text += fmt.Sprintf(" from change %d", k.FromSeq)
		}
		text += ": " + k.State
		if k.Reason != nil {
			text += " (" + strings.TrimPrefix(*k.Reason, k.State+": ") + ")"
		}
		fmt.Fprintln(out, text)
	}
}
