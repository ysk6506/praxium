package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// `praxium api harden` is the one-time hardening of the database for the queries, run by a superuser for the account the server logs in as
// (ADR-0214). The server then starts with -queries alone and is not a superuser: it checks that the database is hardened and does not change it.

const hardenUsage = "usage: praxium api harden -grantee ROLE (-store-dsn-file FILE | -print)"

type hardenFlags struct {
	dsnFile, grantee string
	print            bool
}

func newHardenFlags(f *hardenFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("api harden", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.dsnFile, "store-dsn-file", "", "the file with the connection string of a SUPERUSER of the PostgreSQL database (required without -print; it is used here and kept nowhere)")
	fs.BoolVar(&f.print, "print", false, "print the hardening as one SQL statement and connect to nothing: for a database whose superuser cannot be reached from where this runs "+
		"(pipe it to psql as that superuser)")
	fs.StringVar(&f.grantee, "grantee", "", "the role the server logs in as, which keeps the rights the public loses (required; it has to exist)")
	return fs
}

func parseHardenFlags(args []string) (hardenFlags, error) {
	var f hardenFlags
	fs := newHardenFlags(&f)
	if err := fs.Parse(args); err != nil {
		return f, flagProblem(err)
	}
	switch {
	case fs.NArg() > 0:
		return f, kernel.Errorf(kernel.CodeInvalidValue, "api harden takes flags only, not %q", fs.Arg(0))
	case f.dsnFile == "" && !f.print:
		return f, kernel.Errorf(kernel.CodeInvalidValue, "api harden needs -store-dsn-file, or -print")
	case f.dsnFile != "" && f.print:
		return f, kernel.Errorf(kernel.CodeInvalidValue, "api harden takes -store-dsn-file or -print, not both")
	case f.grantee == "":
		return f, kernel.Errorf(kernel.CodeInvalidValue, "api harden needs -grantee, the role the server logs in as")
	}
	return f, nil
}

// runHarden is `praxium api harden`.
func runHarden(args []string, stdout, stderr io.Writer, w wiring) int {
	f, err := parseHardenFlags(args)
	if err != nil {
		return usageFail(stderr, err, "api harden")
	}
	if f.print {
		_, _ = fmt.Fprintln(stdout, queryexec.HardenScript(f.grantee))
		return exitOK
	}
	ctx, stop := commandContext(w)
	defer stop()
	pool, err := openPool(ctx, pgLink{dsnFile: f.dsnFile}, w, partStore)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		return exitFailure
	}
	defer func() { _ = pool.Close() }()
	if err := queryexec.HardenFor(ctx, pool.DB(), f.grantee); err != nil {
		_, _ = fmt.Fprintf(stderr, "praxium: the database could not be hardened: %s\nThe account of -store-dsn-file has to own the functions of the catalog (a superuser) and the role %q has to exist.\n", errText(err), f.grantee)
		return exitFailure
	}
	if err := queryexec.CheckHardened(ctx, pool.DB()); err != nil {
		_, _ = fmt.Fprintf(stderr, "praxium: the database is still not hardened: %s\n", errText(err))
		return exitFailure
	}
	_, _ = fmt.Fprintf(stdout, "praxium api harden: the public may no longer run the functions that can do harm; the role %s keeps them. Start the server with -queries.\n", f.grantee)
	return exitOK
}

func hardenHelpEntries(out map[string]helpEntry) {
	out["api harden"] = helpEntry{usage: hardenUsage, body: `Harden the PostgreSQL database for the queries once, as a superuser, for the account the server logs in as.
It takes back from the public the right to run the functions of PostgreSQL that can do harm, to read the view of the sessions and to use the language of DO, and
gives them to -grantee. The server then starts with -queries alone and needs no superuser (it only checks that the database is hardened). It can be run again,
for example after the database is made again. -print writes the statement and connects to nothing, for a PostgreSQL that only its own host reaches as a superuser
(docs/guides/operate-the-server.md, "Queries").
`, flags: func() *flag.FlagSet { return newHardenFlags(&hardenFlags{}) }}
}
