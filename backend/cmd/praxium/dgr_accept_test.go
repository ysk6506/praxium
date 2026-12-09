package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/cli"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the acceptance, of what this build says of the releases it knows, and of the words of the start and of a run that tell the
// way back (ADR-0164). Every helper starts with dgr and none declares a method. The folders, rows and names are made up.

// [REQ-813]
// A server behind the definitions the KG main writes with (here: started without the folder whose set D-2 made the KG, so it holds D-0)
// reads the KG and takes it back through REST, with the command: the dry run says what the next run leaves out of the rows of now and
// writes nothing; while another holds the lease of the KG the acceptance is refused with nothing written; then it writes one row (the cause
// accept) and the server writes; again it has nothing to do. The server of the folder, started again, moves the KG forward by itself, a
// row more. Every row says the standard model it was written with.
func TestDgrAServerBehindTakesTheKGBackThroughRESTAndTheServerAheadMovesItForward(t *testing.T) {
	ctx := context.Background()
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	dsn, file, db := rhsDB(t)
	if code, out, errOut := ingestLedgerInto(t, d, file, dir, writeLedger(t, "org.management_department")); code != exitOK || !strings.Contains(out, "stored D-2") {
		t.Fatalf("the run that makes main: %d %s%s", code, out, errOut)
	}
	client, stop, logged, _ := hldServe(t, dsn, "-dev-roles", "operator")
	code, out, errOut := client("kg", "definitions", "accept", "--dry-run")
	if code != exitOK || !strings.Contains(out, "dry run, nothing written") || !strings.Contains(out, "PhysicalServer (type ") || !strings.Contains(out, "; 3 objects have a value now") ||
		!strings.Contains(out, "the KG wrote with   D-2") || !strings.Contains(out, "the server holds    D-0") {
		t.Fatalf("the dry run: %d %s%s", code, out, errOut)
	}
	if rows := rhsEvents(t, dsn); len(rows) != 1 {
		t.Fatalf("the dry run wrote: %+v", rows)
	}

	models, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	noErrDgr(t, "models", err)
	st, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Models: models})
	noErrDgr(t, "open", err)
	t.Cleanup(func() { _ = st.Close() })
	main, err := st.GetKG(ctx, graph.MainAlias)
	noErrDgr(t, "main", err)
	lease, err := st.AcquireLease(ctx, graph.LeaseRequest{KG: main.ID, Owner: "dgr-a-run", Semantic: ingestsvc.Semantic, TTL: time.Minute, Now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)})
	noErrDgr(t, "the lease of a run", err)
	if code, _, errOut := client("kg", "definitions", "accept"); code != cli.ExitConflict || !strings.Contains(errOut, "lease_held") {
		t.Fatalf("an acceptance while a run holds the lease: %d %s", code, errOut)
	}
	noErrDgr(t, "release", st.ReleaseLease(ctx, lease))
	if rows := rhsEvents(t, dsn); len(rows) != 1 {
		t.Fatalf("a refused acceptance wrote: %+v", rows)
	}

	code, out, errOut = client("--json", "kg", "definitions", "accept")
	var data map[string]any
	if err := json.Unmarshal([]byte(out), &data); code != exitOK || err != nil || data["outcome"] != "accepted" || data["from_change_seq"] == nil {
		t.Fatalf("the acceptance: %d %s%s", code, out, errOut)
	}
	rows := rhsEvents(t, dsn)
	if len(rows) != 2 || rows[1].Cause != graph.DefinitionsAccept || rows[1].SetNo != 0 || rows[1].FromSeq != int64(data["from_change_seq"].(float64)) {
		t.Fatalf("the record after the acceptance: %+v", rows)
	}
	if !strings.Contains(logged(), "took a KG back to the definitions it holds") || !strings.Contains(logged(), `"event":"kg_definitions_accepted"`) {
		t.Fatalf("the server does not say it took the KG back: %s", logged())
	}
	if code, out, _ := client("kg", "definitions", "accept"); code != exitOK || !strings.Contains(out, "nothing to do") {
		t.Fatalf("an acceptance again: %d %s", code, out)
	}
	stop()

	_, stopAhead, loggedAhead, _ := hldServe(t, dsn, "-store-data-dir", dir)
	stopAhead()
	if rows = rhsEvents(t, dsn); len(rows) != 3 || rows[2].Cause != graph.DefinitionsFollow || rows[2].SetNo != 2 || !strings.Contains(loggedAhead(), "moved a KG") {
		t.Fatalf("the server of the folder after the acceptance: %+v %s", rows, loggedAhead())
	}
	if n := rhsText(t, db, `SELECT count(*)::text FROM kg_definition_event WHERE standard_hash IS NOT NULL`); n != "3" {
		t.Fatalf("the rows that say their standard model: %s", n)
	}

	// a shape a newer generator made is refused with its reason and the backup; a KG that is not there is not found
	if _, err := db.Exec(`UPDATE kg_schema_state SET generator_version = generator_version + 1`); err != nil {
		t.Fatal(err)
	}
	client, stop, _, _ = hldServe(t, dsn, "-dev-roles", "operator")
	defer stop()
	if code, _, errOut := client("kg", "definitions", "accept", "--dry-run"); code != cli.ExitConflict || !strings.Contains(errOut, "kg_schema_mismatch") || !strings.Contains(errOut, "restore the backup") {
		t.Fatalf("an acceptance of a shape of a newer generator: %d %s", code, errOut)
	}
	if code, _, errOut := client("kg", "definitions", "accept", "--kg", "kg-00000000000dead1"); code != cli.ExitNotFound {
		t.Fatalf("an acceptance of a KG that is not there: %d %s", code, errOut)
	}
}

// [REQ-813]
// A refusal for the state of the KG says its reason and keeps the error it came from; any other error passes as it is.
func TestDgrARefusalForTheStateOfTheKGKeepsItsCause(t *testing.T) {
	held := kernel.Errorf(graph.CodeLeaseHeld, "the lease of the KG is held")
	got := acceptRefusal(held)
	var st interface{ AcceptState() string }
	if !errors.As(got, &st) || st.AcceptState() != "lease_held" || got.Error() != held.Error() || !errors.Is(got, held) {
		t.Fatalf("a refusal for the state: %v", got)
	}
	other := errors.New("the database is gone")
	if acceptRefusal(other) != other {
		t.Fatal("another error was changed")
	}
}

// noErrDgr fails the test on an error.
func noErrDgr(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// [REQ-815]
// praxium version --compat says of every release this build holds the record of whether the build can be taken back to it, by the numbers
// of the formats and the standard model; --json gives the same to a program; --record gives the record of this build that a release adds.
// A release the build raised a format of, or whose standard model this build does not only add to, needs the backup from before; one whose
// record has no number of a format does not read that format; the record of this build's own version is not a release before it.
func TestDgrTheVersionSaysWhetherTheBuildCanBeTakenBackToEachRelease(t *testing.T) {
	d := modelWiring(t)
	var out, errOut bytes.Buffer
	// The records of the releases say generator 15: a build that raised the generator since (ADR-0198 made it 16) cannot be taken back to them without the
	// backup from before the upgrade, and one that did not can.
	want, wantBack := "back to 0: can go back", backCan
	if pgschema.GeneratorVersion > 15 {
		want, wantBack = "back to 0: needs the backup from before the upgrade (generator 15 -> "+strconv.Itoa(pgschema.GeneratorVersion)+")", backBackup
	}
	if code := execute([]string{"version", "--compat"}, &out, &errOut, d); code != exitOK || !strings.Contains(out.String(), want) ||
		!strings.Contains(out.String(), "generator ") {
		t.Fatalf("version --compat: %d %s%s", code, out.String(), errOut.String())
	}
	out.Reset()
	var rep compatReport
	if code := execute([]string{"version", "--compat", "--json"}, &out, &errOut, d); code != exitOK || json.Unmarshal(out.Bytes(), &rep) != nil ||
		len(rep.Releases) == 0 || rep.Releases[0].Back != wantBack || rep.Formats["storage"] == 0 {
		t.Fatalf("version --compat --json: %d %s", code, out.String())
	}
	out.Reset()
	if code := execute([]string{"version", "--record", "9.9.9"}, &out, &errOut, d); code != exitOK {
		t.Fatalf("version --record: %d %s", code, errOut.String())
	}
	rec, err := pgschema.ParseRelease(out.Bytes())
	if err != nil || rec.Version != "9.9.9" || rec.Formats["generator"] != pgschema.GeneratorVersion || rec.Standard.RegistryHash != rep.Standard {
		t.Fatalf("the record: %+v %v", rec.Formats, err)
	}
	for _, args := range [][]string{{"version", "--bogus"}, {"version", "--json"}, {"version", "--compat", "word"}, {"version", "--record", "a/b"}} {
		errOut.Reset()
		if code := execute(args, &out, &errOut, d); code != exitUsage || !strings.Contains(errOut.String(), "version") {
			t.Errorf("%v: %d %s", args, code, errOut.String())
		}
	}

	now := rec.Standard
	more := now
	more.Types = append(append([]pgschema.TypeSummary(nil), now.Types...), pgschema.TypeSummary{TypeNo: 9999})
	releases := []pgschema.Release{{Version: "0.1.0", Formats: map[string]int{"generator": 1, "storage": 2}, Standard: now},
		{Version: "0.2.0", Formats: map[string]int{"generator": pgschema.GeneratorVersion}, Standard: now},
		{Version: "0.3.0", Formats: map[string]int{"generator": pgschema.GeneratorVersion}, Standard: more},
		{Version: "0.4.0", Formats: map[string]int{}, Standard: now}}
	lines := compatOf(releases, "0.4.0", buildFormats(), now)
	if len(lines) != 3 || lines[0].Back != backBackup || len(lines[0].Raised) != 1 || !strings.HasPrefix(lines[0].Raised[0], "generator 1 -> ") ||
		lines[1].Back != backCan || lines[2].Back != backBackup || lines[2].Raised[0] != "standard_model" {
		t.Fatalf("the lines: %+v", lines)
	}
	out.Reset()
	printCompat(&out, compatReport{Version: "x", Formats: buildFormats(), Releases: lines})
	if !strings.Contains(out.String(), "back to 0.1.0: needs the backup from before the upgrade (generator 1 -> ") {
		t.Fatalf("the lines for a person:\n%s", out.String())
	}
	out.Reset()
	printCompat(&out, compatReport{Version: "x", Formats: buildFormats()})
	if !strings.Contains(out.String(), "none before this build") {
		t.Fatalf("no release:\n%s", out.String())
	}
}

// dgrRaiser is an adjuster (the one of the tests of the adjustment) that also says the KGs an older generator made.
type dgrRaiser struct {
	sadStore
	raises  []pgstore.GeneratorRaise
	listErr error
}

func (r dgrRaiser) GeneratorsBehind(context.Context) ([]pgstore.GeneratorRaise, error) {
	return r.raises, r.listErr
}

// [REQ-815]
// Before the start brings the storage schema of a KG up from an older generator, it says that a build of that generator cannot open the
// KG after it and that the way back is the backup; a list it cannot read is a warning. A run whose definitions do not compile with the
// model the server holds (a mapping of an attribute a newer release added) fails as a setting and says to put the definitions back.
func TestDgrTheStartSaysBeforeItRaisesTheGeneratorAndARunSaysTheWayBack(t *testing.T) {
	kg := hldKG(t, "kg-0000000000000d64")
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	adjusted := sadStore{done: []pgstore.SchemaStartup{{KG: kg, Adjusted: true}}}
	if _, err := adjustSchemasSaid(context.Background(), dgrRaiser{sadStore: adjusted, raises: []pgstore.GeneratorRaise{{KG: kg, From: 13, To: 14}}}, log); err != nil {
		t.Fatal(err)
	}
	text := logs.String()
	first := strings.Index(text, "about to bring the storage schema")
	if first < 0 || first > strings.Index(text, "brought the storage schema of a KG up") || !strings.Contains(text, `"from_generator":13`) ||
		!strings.Contains(text, "backup made before") {
		t.Fatalf("the start does not say it first: %s", text)
	}
	logs.Reset()
	_, _ = adjustSchemasSaid(context.Background(), dgrRaiser{sadStore: adjusted, listErr: errors.New("no list")}, log)
	if !strings.Contains(logs.String(), "could not list the KGs") {
		t.Fatalf("a list that cannot be read: %s", logs.String())
	}

	cause := kernel.Errorf(kernel.CodeInvalidValue, "the mapping src_a names org.no_such_attribute")
	run := (&heldError{dir: "data", cause: cause, compile: true}).runCause()
	if kernel.CodeOf(run) != kernel.CodeInvalidValue || !strings.Contains(run.Error(), "praxium definitions revert") || !strings.Contains(run.Error(), "org.no_such_attribute") {
		t.Fatalf("the words of a run: %v", run)
	}
	if other := (&heldError{dir: "data", cause: cause}).runCause(); other != cause {
		t.Fatalf("a folder that cannot be read: %v", other)
	}
	if start := (&heldError{dir: "data", cause: cause, compile: true}).atStart().Error(); !strings.Contains(start, "praxium definitions revert") {
		t.Fatalf("the words of the start: %s", start)
	}
}
