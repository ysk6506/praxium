package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/filejournal"
	"github.com/ysk6506/praxium/backend/internal/identityfile"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/secretsfile"
)

// Whether a build can be taken back to a release before it (ADR-0142 decision 21, ADR-0164). A build that raised the number of a
// format of its storage or its files cannot: the release before does not read what this build wrote, and the way back is the backup
// from before the upgrade. A build that raised none can: the release before opens the KGs and reads them at once, and writes after
// praxium kg definitions accept. The build holds the records of the releases (pgschema.Releases), so it says this of every one of
// them; the notes of a release take the line of the release before it, and the release adds its own record with --record.

// buildFormats are the numbers of the formats this build writes, by the names a record keeps them under.
func buildFormats() map[string]int {
	return map[string]int{
		"generator":        pgschema.GeneratorVersion,
		"storage":          pgconn.StorageFormat,
		"definitions_file": definitionsfile.FormatVersion,
		"secrets_file":     secretsfile.FormatVersion,
		"identity_file":    identityfile.FormatVersion,
		"journal":          filejournal.FormatVersion,
	}
}

// compatLine is what this build says of one release before it.
type compatLine struct {
	Version string `json:"version"`
	// Back is can_go_back or needs_backup.
	Back string `json:"back"`
	// Raised are the formats this build has a higher number of than the release, as "name from -> to", by name; and
	// "standard_model" when the standard model is not an addition to the release's.
	Raised []string `json:"raised"`
	// Changed are the numbers that are not the release's (buildNumbers), as "name from -> to", by name: the computation rules (the first run of each source
	// stops at the safeguard computation_rules_changed in either direction) and the migrations (the build before reads a database that has more of them).
	// They do not change Back.
	Changed []string `json:"changed"`
}

// The two answers of a line.
const (
	backCan    = "can_go_back"
	backBackup = "needs_backup"
)

// compatOf says of each release before this build (every record but one named by this build's version) whether the build can be taken
// back to it. A format the release has no number of is one it does not read at all, and leaves alone.
func compatOf(releases []pgschema.Release, own string, formats map[string]int, now pgschema.Manifest) []compatLine {
	var out []compatLine
	for _, r := range releases {
		if r.Version == own {
			continue
		}
		line := compatLine{Version: r.Version, Back: backCan, Raised: []string{}, Changed: []string{}}
		names := make([]string, 0, len(formats))
		for name := range formats {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if had, ok := r.Formats[name]; ok && formats[name] > had {
				line.Raised = append(line.Raised, fmt.Sprintf("%s %d -> %d", name, had, formats[name]))
			}
		}
		if pgschema.AdditiveSince([]pgschema.Release{r}, now) != nil {
			line.Raised = append(line.Raised, "standard_model")
		}
		if len(line.Raised) > 0 {
			line.Back = backBackup
		}
		out = append(out, line)
	}
	return out
}

// withNumbers says on each line which of the numbers of the build are not the release's. A release whose record has no number of one says nothing of it.
// The lines are those compatOf made of the same releases (the one of the build's own version is not among them).
func withNumbers(lines []compatLine, releases []pgschema.Release, numbers map[string]int) {
	byVersion := map[string]pgschema.Release{}
	for _, r := range releases {
		byVersion[r.Version] = r
	}
	for i := range lines {
		r := byVersion[lines[i].Version]
		for _, name := range sortedNames(numbers) {
			if had, ok := r.Numbers[name]; ok && numbers[name] != had {
				lines[i].Changed = append(lines[i].Changed, fmt.Sprintf("%s %d -> %d", name, had, numbers[name]))
			}
		}
	}
}

// sortedNames are the names of a map of numbers, in order.
func sortedNames(m map[string]int) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// compatReport is what `praxium version --compat` says.
type compatReport struct {
	Version string         `json:"version"`
	Formats map[string]int `json:"formats"`
	// Numbers are the computation rules and the migrations of the build (buildNumbers).
	Numbers  map[string]int `json:"numbers"`
	Standard string         `json:"standard_model_hash"`
	Releases []compatLine   `json:"releases"`
}

// compatNow is the report of this build: the one `praxium version --compat` prints and GET /v1/server-info gives as its section compat (ADR-0256), made by
// this one function so that the two cannot differ.
func compatNow() (compatReport, error) {
	now, err := pgschema.StandardManifest()
	if err != nil {
		return compatReport{}, err
	}
	releases, err := pgschema.Releases()
	if err != nil {
		return compatReport{}, err
	}
	rep := compatReport{Version: version, Formats: buildFormats(), Numbers: buildNumbers(), Standard: now.RegistryHash}
	rep.Releases = compatOf(releases, version, rep.Formats, now)
	withNumbers(rep.Releases, releases, rep.Numbers)
	return rep, nil
}

// versionOf handles `praxium version`: what the build is, or with flags runVersionCommand.
func versionOf(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runVersion(stdout)
	}
	return runVersionCommand(args, stdout, stderr)
}

// runVersionCommand handles `praxium version` with flags: --compat says whether this build can be taken back to each release it knows
// (--json for a program), and --record NAME prints the record of this build to add under the records of the releases.
func runVersionCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	compat := fs.Bool("compat", false, "")
	asJSON := fs.Bool("json", false, "")
	record := fs.String("record", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || (!*compat && *record == "") {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "version takes --compat [--json] or --record NAME"), "version")
	}
	if *record != "" {
		now, err := pgschema.StandardManifest()
		if err != nil {
			fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
			return exitFailure
		}
		return printRecord(stdout, stderr, *record, now)
	}
	rep, err := compatNow()
	if err != nil {
		fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		return exitFailure
	}
	if *asJSON {
		return writeJSON(stdout, stderr, rep)
	}
	printCompat(stdout, rep)
	return exitOK
}

// printRecord prints the record of this build under the name of its release, as one line of JSON.
func printRecord(stdout, stderr io.Writer, name string, now pgschema.Manifest) int {
	r := pgschema.Release{Version: name, Formats: buildFormats(), Numbers: buildNumbers(), Standard: now}
	raw, err := json.Marshal(r)
	if err == nil {
		_, err = pgschema.ParseRelease(raw)
	}
	if err != nil {
		return usageFail(stderr, err, "version")
	}
	// one line: the formatter of the repository lays it out (pnpm -s biome format --write), and keeps short objects on one line
	fmt.Fprintf(stdout, "%s\n", raw)
	return exitOK
}

// writeJSON prints v as indented JSON.
func writeJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		return exitFailure
	}
	return exitOK
}

// printCompat prints the report for a person: the formats, the standard model, and one line for each release.
func printCompat(w io.Writer, rep compatReport) {
	list := func(m map[string]int) string {
		parts := make([]string, 0, len(m))
		for _, name := range sortedNames(m) {
			parts = append(parts, fmt.Sprintf("%s %d", name, m[name]))
		}
		return strings.Join(parts, ", ")
	}
	fmt.Fprintf(w, "praxium %s\nformats:         %s\nnumbers:         %s\nstandard model:  %s\n", rep.Version, list(rep.Formats), list(rep.Numbers), rep.Standard)
	if len(rep.Releases) == 0 {
		fmt.Fprintln(w, "releases:        none before this build")
		return
	}
	for _, l := range rep.Releases {
		if l.Back == backCan {
			fmt.Fprintf(w, "back to %s: can go back (it reads the KGs at once; it writes after praxium kg definitions accept)\n", l.Version)
		} else {
			fmt.Fprintf(w, "back to %s: needs the backup from before the upgrade (%s)\n", l.Version, strings.Join(l.Raised, ", "))
		}
		if len(l.Changed) > 0 {
			fmt.Fprintf(w, "                 other numbers that differ: %s (a computation_rules difference stops the first run of each source at the safeguard computation_rules_changed)\n", strings.Join(l.Changed, ", "))
		}
	}
}
