package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"

	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

const localUsage = "usage: praxium local -store-dsn-file <file> [-data-dir <folder>] [-addr host:port] [-mcp=false]"

const localBody = `Serves the KG you built from your own files, with the API and the web UI, on this computer (127.0.0.1 by default).
The KG is the KG main of the PostgreSQL database whose connection string is in -store-dsn-file, the database that
"praxium ingest run -store-dsn-file <file>" reads files into (ADR-0139). It puts nothing made up into it, and prints an
address to open in a browser. The address carries a token made for this run (after the #, which the browser never
sends to the server). Press Ctrl+C to stop.

Local mode is for one person on their own computer. The sign-in is weak and it is not for production. The server only
reads: run "praxium ingest run" while it runs, and the next request sees the new version. It does not run sources
itself (no -source-ingestion: the files are read by "praxium ingest run").

-data-dir is the folder of the definitions (the organization properties of "praxium model apply"), which the server
only reads, as "praxium api serve -store postgres -store-data-dir" does. A data folder of an older version, which held
the KG itself, is not read: ingest the files again into PostgreSQL.

The same server also speaks MCP, read-only, at POST /mcp with the token of the run (-mcp=false turns it off).

If the database holds no KG main yet, it tells you to run "praxium ingest run -store-dsn-file <file> ..." first
("praxium ingest init" writes examples to start from).

example:
  praxium ingest init -out example
  praxium ingest run -store-dsn-file db.dsn -source example/csv/source.json ...   (the commands "ingest init" prints)
  praxium local -store-dsn-file db.dsn
`

type localOptions struct {
	addr, dataDir, dsnFile string
	mcp                    mcpOptions
}

func newLocalFlags(o *localOptions) *flag.FlagSet {
	fs := flag.NewFlagSet("local", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.addr, "addr", localDefaultAddr, "where to listen, host:port; an address other than this computer's own is warned about")
	fs.StringVar(&o.dsnFile, "store-dsn-file", "", "the file with the connection string of the PostgreSQL database that praxium ingest run read into (required)")
	fs.StringVar(&o.dataDir, "data-dir", "", "the folder of the definitions the server reads (organization properties); it holds no KG")
	addMCPFlags(fs, &o.mcp, true)
	return fs
}

// localHelpEntries are the help entries of this file's commands.
func localHelpEntries(out map[string]helpEntry) {
	out["local"] = helpEntry{usage: localUsage, body: localBody, flags: func() *flag.FlagSet { return newLocalFlags(&localOptions{}) }}
}

func parseLocal(args []string) (localOptions, error) {
	var o localOptions
	fs := newLocalFlags(&o)
	if err := fs.Parse(args); err != nil {
		return o, flagProblem(err)
	}
	noteMCPFlags(fs, &o.mcp)
	if fs.NArg() != 0 {
		return o, kernel.Errorf(kernel.CodeInvalidValue, "local takes no arguments")
	}
	if err := checkAddr(o.addr); err != nil {
		return o, err
	}
	if o.dsnFile == "" {
		return o, kernel.Errorf(kernel.CodeInvalidValue, "local needs -store-dsn-file <file>: the file with the connection string of the PostgreSQL database "+
			"that praxium ingest run read into (a data folder no longer holds a KG)")
	}
	return o, nil
}

// runLocal is `praxium local`: the KG main of the PostgreSQL database, served with the web UI for the person who built it.
func runLocal(args []string, stdout, stderr io.Writer, w wiring) int {
	o, err := parseLocal(args)
	if err != nil {
		return usageFail(stderr, err, "local")
	}
	if err := serveLocal(o, stdout, stderr, w); err != nil {
		fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		return exitFailure
	}
	fmt.Fprintln(stdout, "praxium local stopped")
	return exitOK
}

// ingestHint is the way to a KG of the database, for the messages that find none.
func ingestHint(dsnFile string) string {
	return fmt.Sprintf("first build one with: praxium ingest run -store-dsn-file %s -source <source.json> -mapping <mapping.json> -input <dataset>=<file> "+
		"(examples: praxium ingest init)", dsnFile)
}

func serveLocal(o localOptions, stdout, stderr io.Writer, w wiring) error {
	return serveSession(session{
		addr: o.addr, dataDir: o.dataDir, dsnFile: o.dsnFile, warnAbout: "local-mode", mcp: o.mcp,
		// the first closed beta serves the standard model only (ADR-0139): a model with organization properties is refused before the KGs
		// follow it (ADR-0152)
		admit: ingest.RequireStandardModel,
		load: func(ctx context.Context, store graph.Store, _ *model.Registry) (*devload.Report, error) {
			return nil, requireKG(ctx, store, o.dsnFile)
		},
		announce: func(out io.Writer, addr net.Addr, token string, _ *devload.Report, built bool) {
			announceLocal(out, addr, token, built)
		},
	}, stdout, stderr, w)
}

// requireKG refuses a database that holds no KG main to serve, or one whose first run did not finish.
func requireKG(ctx context.Context, store graph.Store, dsnFile string) error {
	kg, err := store.GetKG(ctx, graph.MainAlias)
	switch {
	case kernel.CodeOf(err) == graph.CodeKGNotFound:
		return kernel.Errorf(kernel.CodeNotFound, "the database of %s holds no KG main; %s", dsnFile, ingestHint(dsnFile))
	case err != nil:
		return err
	case kg.State == graph.StateBuilding:
		return kernel.Errorf(kernel.CodeInvalidValue, "the KG main of the database of %s was never completed (its first ingest run did not finish); "+
			"run praxium ingest run again", dsnFile)
	}
	return nil
}

// announceLocal says what local mode is and where to go.
func announceLocal(out io.Writer, addr net.Addr, token string, webBuilt bool) {
	fmt.Fprintln(out, "Praxium local mode: for one person on their own computer. The sign-in is weak and this is not for production.")
	fmt.Fprintln(out, "Serving the KG main of the PostgreSQL database.")
	announceWhere(out, connectURL(addr, token), token, webBuilt)
	fmt.Fprintln(out, "Press Ctrl+C to stop. praxium ingest run may run while it serves; the next request sees the new version.")
}
