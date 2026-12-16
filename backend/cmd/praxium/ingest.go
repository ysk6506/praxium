package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// exitProblems is the exit code of `ingest run -fail-on-problem` when the run set problems aside (ADR-0041).
const exitProblems = 20

const ingestRunUsage = "usage: praxium ingest run -store-dsn-file <file> -source <source.json> -mapping <mapping.json> -input <dataset>=<file> [-input ...] " +
	"(or, for an http or postgres source, [-credential <secret id>.<field>=<file> ...] [-source-plaintext-ranges <cidr,...>] [-source-deny-ranges <cidr,...>] without -input) " +
	"[-kg main] [-data-dir <folder>] [-accept <reason>,...] [-json] [-fail-on-problem] [-times N]"

const ingestRunBody = `Reads files into a KG of the PostgreSQL store with the ingestion flow of the server (ADR-0139): receiving, the comparison with the
raw records, identification, the computation of the objects and links, the difference, the safeguards, the apply and the cleaning.
The files are only read. The source definition says which datasets there are and how each file is parsed (CSV or JSON Lines); the
mapping definition says which objects and links they make. The format of both, field by field, is in docs/guides/ingest-definitions.md
of the Praxium repository; "praxium ingest init" writes a copy of it as ingest-definitions.md. "praxium ingest inspect -input <file>
-emit-source" drafts the source definition of a file. A dataset of an Excel workbook (parser xlsx) is refused before anything is read:
this version does not ingest workbooks; save the sheet as CSV UTF-8.

-store-dsn-file is the file with the connection string of the PostgreSQL database (as for "praxium api serve -store postgres"); the
string is read from the file only and never printed. The KG is -kg (default main, which is made when there is none). The record of
what earlier runs saw (the raw records, how often a row was missing) is in the database, so the next run goes on from there: a row
that stays away from complete runs is retired only after 3 of them and 24 hours.

Without -data-dir the run computes with the two files only, and refuses a KG that has other sources (their definitions would be
missing). With -data-dir <folder> the two documents are first stored in the definition store of the folder, as "praxium ingest
import" does, and the run computes with every source and mapping stored there (the folder of "praxium api serve -store-data-dir").

An http or postgres source is read as a server reads it, with no -input and no secret store: the values of the secrets it names come
from files, -credential <secret id>.<field>=<file> (token; or username and password), never from an argument, and are kept in memory
for the run only.

A dataset with no -input is not collected in this run and keeps what it had. A -input that names a dataset the source does not define
is an error. When the definitions have mistakes, every mistake is told, one to a line (the source definition first), and the last
line says how many there are.

Safeguards: a run that would close many objects of a type (mass_loss: 10 % and at least 5, or 500 or more) or for which no dataset
was read (incomplete, every dataset left out) is stopped before it applies anything. Read the reasons it prints, then run again with
-accept mass_loss (or incomplete) to let it apply. A run after the definitions changed (definitions_changed) or after a version of
the program whose rules for choosing between the values of the sources are other ones (computation_rules_changed: the definitions did
not change) is not stopped here: it computes the whole KG again.

Stopping: Ctrl-C leaves the run where it is; the same command run again on this computer goes on with it. A run that a server or
another computer holds is taken over only once its lease has run out (about a minute after its holder stopped).

Reading the output (one block for each run; with -json the same as one JSON object a line):
  ingest run=N source=... kg=... end=...   the run, and how it ended (succeeded, canceled, failed) or why it stopped for now
  dataset ...           a line for each dataset received: pages, records, unreadable lines, skipped rows, coverage (complete,
                        seen_only, incomplete), and what the comparison made of the records: added, modified, unchanged, deleted
                        (closed), unseen (not in the file this time, not yet retired), returned, duplicates, released
  identify ...          the objects found or made: bound, new_objects, new_keys, dropped, unresolved, lost_claims, left, unsettled
  expand, recompute, links, isolate
                        what the computation read and wrote; recompute_retiring_all and expand_retiring_new count the objects
                        that are to be closed; multi_source_attributes counts the attributes of the objects computed that two
                        sources or more gave, and decided_by_source_id the ones of them decided by the ids of sources whose
                        ranks are the same (give the sources ranks to decide them)
  diff rows=N ...       the rows of the difference and the objects it closes (retired_objects); a diff line for each kind,
                        type and change (object, link, key, identifier; added, changed, retired)
                        skipped: rows passed over that are no records, such as a row whose natural key columns are all
                        empty when the dataset says ignore_rows_without_key (skipped_no_key in the output of older versions)
  time step=Nms ...     how long each step of the run took, in milliseconds, in the order of the steps: read, prepare and stage (the
                        receiving: reading the files, making the keys of the rows, writing the pages), rawdiff, identify, expand,
                        recompute, links, isolate and diff (the computing), apply, volatile and settle (with -json: times)
  problems kind=N       the problems of this run by kind. Kinds: shape_changed (a dataset not read at all: a column it
                        declares is not in the header, or the file cannot be read as the dataset says), unreadable_line,
                        duplicate_key, undeclared_column (a column of the file no dataset column reads; counted, not listed;
                        ignore_undeclared_columns turns it off), invalid_value (the object is made without that value),
                        missing_identity, value_without_object, link_target_missing, link_target_ambiguous, cardinality,
                        source_conflict (two rows give one value, or one link, differently; the reason ends with what
                        decided: the rank of the attribute, the rank of the source, the ids of sources of one rank, or the
                        later record of the same source), identity_conflict,
                        context_parent_missing, missing_name, incomplete_capture
  warning code=N        what asks to be looked at that is no problem of a record
  notice code=N         what passed and asks a look, counted apart from the problems: general_rule_link is the number of link
                        definitions that no known combination of the model allows and a general rule does (a member of a
                        group, a group in a group, a dependency on a group where one on a member is known); -fail-on-problem
                        does not fail for a notice
  guard code ...        a reason of the safeguards, and whether it stopped the run; a reason that did not stop it is followed by
                        a note line that says what it did (definitions_changed, computation_rules_changed and first_apply: the
                        run computed the whole KG)
  problem ...           the problems the records of the source have now (the first 20): kind, dataset, key, field and why
  last line             completed without problems, or completed with N problems

Exit codes:
  0    the run finished (also when it set problems aside; they are counted on the last line)
  1    the run failed, was stopped by a safeguard, or was left (Ctrl-C); the database cannot be reached; a definition or file is wrong
  2    the command line is wrong (including a -input for a dataset the source does not define, and no -store-dsn-file)
  20   the run finished with problems and -fail-on-problem was given

example:
  praxium ingest init -out example
  praxium ingest run -store-dsn-file db.dsn -source example/csv/source.json -mapping example/csv/mapping.json \
    -input ds_racks=example/csv/racks.csv -input ds_servers=example/csv/servers.csv
`

// inputList is the repeated -input <dataset>=<file>.
type inputList map[string]string

func (l inputList) String() string { return fmt.Sprint(map[string]string(l)) }

func (l inputList) Set(v string) error {
	ds, file, ok := strings.Cut(v, "=")
	if !ok || ds == "" || file == "" {
		return fmt.Errorf("-input wants <dataset>=<file>, got %q", v)
	}
	l[ds] = file
	return nil
}

// ingestFlags is what the command line of one ingestion run says.
type ingestFlags struct {
	source, mapping, dataDir string
	inputs                   inputList
	times                    int
	failOnProblem            bool
	dsnFile, kg, accept      string
	hashKeyFile              string
	jsonOut                  bool
	// credentials and ranges are what a run of a source that is not a file source reads by, without a secret store (REQ-441): the files of the fields of
	// the secrets it names, and the operator's address lists.
	credentials credentialList
	ranges      sourceOptions
	// falkor are the flags of the copy of the KG into FalkorDB after each run (falkor.go, ADR-0172).
	falkor falkorOptions
}

func newIngestRunFlags(f *ingestFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("ingest run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.source, "source", "", "the source definition (JSON): the datasets and how each file is parsed")
	fs.StringVar(&f.mapping, "mapping", "", "the mapping definition (JSON): which objects and links the datasets make")
	fs.Var(f.inputs, "input", "the file of a dataset, <dataset>=<file>; repeat it for every dataset")
	fs.StringVar(&f.dsnFile, "store-dsn-file", "", "the file with the connection string of the PostgreSQL database the KG is in (required)")
	fs.StringVar(&f.kg, "kg", "main", "the KG to read into, by id or name (main is made when there is none)")
	fs.StringVar(&f.hashKeyFile, "hash-key-file", "", "the hash key file of the installation, the key the confidential values of the KG are hashed with (default: <your configuration folder>/praxium/keys/<token of the installation>.hash.key)")
	fs.StringVar(&f.dataDir, "data-dir", "", "store the two documents in the definition store of this folder first and compute with every source stored there (default: the two files only)")
	fs.StringVar(&f.accept, "accept", "", "let the run apply although these reasons of the safeguards were found, comma separated (mass_loss, incomplete, first_apply, definitions_changed, computation_rules_changed)")
	fs.BoolVar(&f.jsonOut, "json", false, "print each run as one JSON object a line instead of the lines for a person")
	fs.Var(&f.credentials, "credential", "a field of a secret an http or postgres source names, <secret id>.<field>=<file> (the value is read from the file, never from the argument); repeat it for every field")
	fs.StringVar(&f.ranges.plaintextRanges, "source-plaintext-ranges", "", "an http or postgres source: IP addresses and ranges (CIDR, comma separated) it may be reached at without TLS, besides the loopback")
	fs.StringVar(&f.ranges.denyRanges, "source-deny-ranges", "", "an http or postgres source: IP addresses and ranges (CIDR, comma separated) it may not be reached at, besides those always refused")
	fs.IntVar(&f.times, "times", 1, "run N times on the same files, to show that a second run changes nothing (1 to 20)")
	fs.BoolVar(&f.failOnProblem, "fail-on-problem", false, "exit with code 20 when the run set problems aside (default: exit 0)")
	addFalkorFlags(fs, &f.falkor)
	return fs
}

// ingestHelpEntries are the help entries of this file's commands.
func ingestHelpEntries(out map[string]helpEntry) {
	out["ingest"] = helpEntry{usage: "usage: praxium ingest init|inspect|run|import|rekey ...", body: `Bring in your data: files in, a KG out.
  init      write example definitions and sample files, to try the steps
  inspect   look at a file before writing a mapping for it (-emit-source drafts its source definition)
  run       read files into a KG of the PostgreSQL store (-store-dsn-file)
  import    store a source definition and its mapping in the definition store of a data folder
  rekey     move a KG to the hash key of the installation (the key its confidential values are hashed with)
The two definition files (source.json: the datasets and how each file is read; mapping.json: the objects and links they
make) are described field by field in docs/guides/ingest-definitions.md of the Praxium repository
("praxium ingest init" writes a copy of it).
Run "praxium ingest <command> --help" for the flags.
`}
	out["ingest run"] = helpEntry{usage: ingestRunUsage, body: ingestRunBody, flags: func() *flag.FlagSet { return newIngestRunFlags(&ingestFlags{inputs: inputList{}}) }}
	importHelpEntry(out)
	rekeyHelpEntry(out)
}

func parseIngestRun(args []string) (ingestFlags, error) {
	f := ingestFlags{inputs: inputList{}}
	fs := newIngestRunFlags(&f)
	if err := fs.Parse(args); err != nil {
		return f, flagProblem(err)
	}
	if fs.NArg() > 0 {
		return f, kernel.Errorf(kernel.CodeInvalidValue, "unexpected argument %q", fs.Arg(0))
	}
	if f.times < 1 || f.times > 20 {
		return f, kernel.Errorf(kernel.CodeInvalidValue, "-times wants a number from 1 to 20, got %d", f.times)
	}
	if f.source == "" || f.mapping == "" {
		return f, kernel.Errorf(kernel.CodeInvalidValue, "ingest run needs -source and -mapping, and for a file source at least one -input")
	}
	if _, err := ingest.CommandLinePolicy(acceptList(f.accept)); err != nil {
		return f, kernel.Errorf(kernel.CodeInvalidValue, "-accept: %s", errText(err))
	}
	return f, nil
}

// acceptList is the reasons -accept names.
func acceptList(text string) []string {
	var out []string
	for _, c := range strings.Split(text, ",") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// inputProblem is a -input the source does not fit, or a command line that lacks what the run needs: a usage error.
type inputProblem struct{ msg string }

func (e inputProblem) Error() string { return e.msg }

// runIngest is `praxium ingest ...`: run, inspect, init and import.
func runIngest(args []string, stdout, stderr io.Writer, w wiring) int {
	if len(args) >= 1 {
		switch args[0] {
		case "inspect":
			return runInspect(args[1:], stdout, stderr, w)
		case "init":
			return runInit(args[1:], stdout, stderr)
		case "import":
			return runIngestImport(args[1:], stdout, stderr, w)
		case "rekey":
			return runIngestRekey(args[1:], stdout, stderr, w)
		}
	}
	if len(args) < 1 || args[0] != "run" {
		fmt.Fprint(stderr, "praxium: ingest needs init, inspect, run or import, or rekey\n"+commandHelps()["ingest"].usage+"\nFor details: praxium ingest --help\n")
		return exitUsage
	}
	return runIngestRun(args[1:], stdout, stderr, w)
}

// runIngestRun is `praxium ingest run`: the flags, the run, and the code of how it ended.
func runIngestRun(args []string, stdout, stderr io.Writer, w wiring) int {
	f, err := parseIngestRun(args)
	if err == nil && len(f.inputs) == 0 && !readsWithoutInput(f, w) {
		err = kernel.Errorf(kernel.CodeInvalidValue, "ingest run needs at least one -input for a file source")
	}
	if err != nil {
		return usageFail(stderr, err, "ingest run")
	}
	problems, err := ingestRun(f, stdout, stderr, w)
	var bad inputProblem
	switch {
	case errors.As(err, &bad):
		return usageFail(stderr, err, "ingest run")
	case err != nil:
		printFailure(stderr, err)
		return exitFailure
	case problems > 0 && f.failOnProblem:
		return exitProblems
	}
	return exitOK
}

// readDefinition reads a definition file whole.
func readDefinition(w wiring, path string) (io.ReadCloser, error) {
	in, err := openTruth(w, path)
	if err != nil {
		return nil, kernel.Wrap(kernel.CodeInvalidValue, err, "cannot read "+path)
	}
	return in, nil
}

// codeWorkbookNotRead is a source with a dataset of an Excel workbook, which the ingestion of this version does not read (ADR-0139).
const codeWorkbookNotRead kernel.Code = "ingest_workbook_not_read"

// loadDefinitions reads and checks the two files: the source (a file source, whose datasets are no workbooks) and the mapping, whose
// id is the source's when it has none. Every mistake of both is told, the source's first.
func loadDefinitions(f ingestFlags, w wiring) (ingest.Source, ingest.Mapping, error) {
	sin, err := readDefinition(w, f.source)
	if err != nil {
		return ingest.Source{}, ingest.Mapping{}, err
	}
	defer sin.Close()
	text, err := io.ReadAll(sin)
	if err != nil {
		return ingest.Source{}, ingest.Mapping{}, kernel.Wrap(kernel.CodeInvalidValue, err, "cannot read "+f.source)
	}
	parse := ingest.ParseSource
	if readsOnServer(adapterOf(text)) {
		parse = ingest.ParseAdapterSource // an http or postgres source, which the command reads with its -credential files (REQ-441)
	}
	src, srcErr := parse(bytes.NewReader(text))
	if srcErr != nil {
		srcErr = withKeyCandidates(srcErr, text, f, w)
	}
	min, err := readDefinition(w, f.mapping)
	if err != nil {
		if srcErr != nil {
			return ingest.Source{}, ingest.Mapping{}, srcErr
		}
		return ingest.Source{}, ingest.Mapping{}, err
	}
	defer min.Close()
	mp, mapErr := ingest.ParseMapping(min)
	if srcErr != nil || mapErr != nil {
		return ingest.Source{}, ingest.Mapping{}, ingest.JoinDefinitionErrors(srcErr, mapErr)
	}
	if mp.ID == "" {
		mp.ID = src.ID
	}
	return src, mp, refuseWorkbooks(src)
}

// refuseWorkbooks refuses a source with a dataset of an Excel workbook before anything is read: this version does not ingest
// workbooks (the decision of the beta, ADR-0139).
func refuseWorkbooks(src ingest.Source) error {
	var books []string
	for _, d := range src.Datasets {
		if d.Parser == ingest.ParserXLSX {
			books = append(books, d.ID)
		}
	}
	if len(books) == 0 {
		return nil
	}
	return kernel.Errorf(codeWorkbookNotRead, "source %s reads an Excel workbook (dataset %s, parser xlsx), which this version does not ingest: "+
		"save the sheet as CSV UTF-8 and read it with parser csv (praxium ingest inspect -input <workbook> shows the sheets and their columns)",
		src.ID, strings.Join(books, ", "))
}

// printFailure writes the error that ended a command. The errors of the definitions come one to a line (those of the set of a data
// folder with the document and its id), and the line after the last tells how many there are; any other error is one line.
func printFailure(stderr io.Writer, err error) {
	if se, ok := ingest.SetErrorsOf(err); ok {
		for _, e := range se.List {
			fmt.Fprintf(stderr, "praxium: %s\n", e.Line())
		}
		fmt.Fprintf(stderr, "praxium: %d problems found in the definitions\n", len(se.List)+se.Omitted)
		return
	}
	de, ok := ingest.DefinitionErrorsOf(err)
	if !ok || len(de.List)+de.Omitted < 2 {
		fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		return
	}
	for _, e := range de.List {
		fmt.Fprintf(stderr, "praxium: %s\n", e.Message)
	}
	if de.Omitted > 0 {
		fmt.Fprintf(stderr, "praxium: %d problems found in the definitions; the first %d are listed\n", len(de.List)+de.Omitted, len(de.List))
		return
	}
	fmt.Fprintf(stderr, "praxium: %d problems found in the definitions\n", len(de.List))
}

// readsWithoutInput says whether the source of the command line is one that is read with no -input: an http or postgres source. A source file that
// cannot be read is not, so the command line is the mistake that is told first.
func readsWithoutInput(f ingestFlags, w wiring) bool {
	in, err := readDefinition(w, f.source)
	if err != nil {
		return false
	}
	defer func() { _ = in.Close() }()
	text, err := io.ReadAll(io.LimitReader(in, 1<<20))
	return err == nil && readsOnServer(adapterOf(text))
}

// readsOnServer says whether a source of the adapter is read by the adapters of the server and not from -input files.
func readsOnServer(adapter string) bool {
	return adapter == ingest.AdapterHTTP || adapter == ingest.AdapterPostgres
}

// adapterOf is the adapter a source document says, "file" when it says none or cannot be read (the parser tells what is wrong).
func adapterOf(text []byte) string {
	var head struct {
		Adapter string `json:"adapter"`
	}
	if json.Unmarshal(text, &head) != nil || head.Adapter == "" {
		return ingest.AdapterFile
	}
	return head.Adapter
}

// checkInputs compares the -input datasets with the datasets the source defines: a name the source does not define
// is an error that lists the names it does; a dataset without a file is a note, since it is simply not collected.
func checkInputs(src ingest.Source, inputs inputList) (notes []string, err error) {
	defined := map[string]bool{}
	var names []string
	for _, ds := range src.Datasets {
		defined[ds.ID] = true
		names = append(names, ds.ID)
	}
	var unknown []string
	for ds := range inputs {
		if !defined[ds] {
			unknown = append(unknown, ds)
		}
	}
	sort.Strings(unknown)
	if len(unknown) > 0 {
		return nil, inputProblem{fmt.Sprintf("-input names %s, which source %s does not define; the datasets it defines are: %s",
			quoteAll(unknown), src.ID, strings.Join(names, ", "))}
	}
	for _, name := range names {
		if _, ok := inputs[name]; !ok {
			notes = append(notes, fmt.Sprintf("note: dataset %s has no -input, so it is not collected in this run (what it had before stays as it is)", name))
		}
	}
	return notes, nil
}

func quoteAll(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = fmt.Sprintf("dataset %q", n)
	}
	return strings.Join(quoted, ", ")
}
