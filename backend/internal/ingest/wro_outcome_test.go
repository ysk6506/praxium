package ingest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the outcome of a run (ADR-0250). The data is made up: the host example.test, the secret sec_inventory and a token that no text may hold.

const wroToken = "wro-token-value-5d21"

// wroRefused is the error of a source that refused the connection at a host and a port, as the adapters make it.
func wroRefused() *SourceError {
	return NewSourceError(SrcConnectionLost, "the source refused the connection: nothing listens at its address and port", nil).
		WithCause(SubConnectRefused, "api.example.test:8443", 0, "")
}

// [REQ-1800] [REQ-1801]
func TestWroTheCauseOfASourceSaysTheSubCodeTheTargetAndTheStatusAndNothingFromTheQuery(t *testing.T) {
	text := CauseText(wroRefused())
	if want := "nothing listens at its address and port (connect_refused, api.example.test:8443)"; !strings.HasSuffix(text, want) {
		t.Errorf("the cause is %q, want it to end with %q", text, want)
	}
	status := NewSourceError(SrcRequestRejected, "the source answered 404 to the request", nil).WithCause(SubHTTPStatus, "api.example.test:443", 404, "")
	if got := CauseText(status); !strings.HasSuffix(got, "(http_status, api.example.test:443, status 404)") {
		t.Errorf("a status is told by its number: %q", got)
	}
	// the finer cause is the cause's and not the fixed reason of the run, which every reader may see
	if reason := RunErrorReason(status); strings.Contains(reason, "api.example.test") || strings.Contains(reason, "http_status") {
		t.Errorf("the reason every reader sees holds the finer cause: %q", reason)
	}
	// what the cause may not hold is taken out of it, from the words of the finer cause too
	secret := NewSourceError(SrcAuthFailed, "the source refused the credentials", nil).WithCause(SubAuthRejected, "api.example.test:443", 401, "token="+wroToken)
	if got := CauseText(secret); strings.Contains(got, wroToken) {
		t.Errorf("the cause holds a value: %q", got)
	}
	if CauseText(NewSourceError(SrcInternal, "a fixed sentence", nil)) != "a fixed sentence" {
		t.Error("an error that has no finer cause gives its message alone")
	}
}

// [REQ-1801] [REQ-1806]
func TestWroARunThatCannotOpenItsSecretFailsWithItsCauseAndIsNeverTakenForAnInputThatIsNotThere(t *testing.T) {
	missing := NewSourceError(SrcSecretUnusable, "the secret the source refers to is not put in yet", kernel.Errorf(kernel.CodeNotFound, "no secret sec_inventory")).
		WithCause(SubSecretNotFound, "secret sec_inventory", 0, "")
	plan := sxScalePlan(t, sourceJSON, mappingJSON)
	// a secret that is not put in has the code not_found under it, and ends the receiving with its cause
	_, err := Intake{Reader: sxScript{err: missing}, Sink: &sxMemory{}, Plan: plan}.Run(context.Background())
	if err == nil || wroKind(err) != SrcSecretUnusable {
		t.Fatalf("the receiving went on: %v", err)
	}
	class, code := ClassifyRunError(err)
	if class != EndConfig || code != CodeSecretUnavailable {
		t.Errorf("the run ends as %s %s", class, code)
	}
	if got := CauseText(err); !strings.Contains(got, "secret_not_found") || !strings.Contains(got, "secret sec_inventory") {
		t.Errorf("the cause is %q", got)
	}
	// a secret that is there and may not be used for the source is another code of the same kind
	denied := NewSourceError(SrcSecretUnusable, "the secret cannot be used", nil).WithCause(SubSecretDenied, "secret sec_inventory", 0, "")
	if _, code := ClassifyRunError(denied); code != "source_secret_unusable" {
		t.Errorf("a secret that is refused ends as %s", code)
	}
	// the plain error not_found of a reader is the dataset it does not give, and is left alone as before
	rep, err := Intake{Reader: sxScript{err: kernel.Errorf(kernel.CodeNotFound, "not given")}, Sink: &sxMemory{}, Plan: &Plan{Source: Source{Datasets: []Dataset{{ID: "ds_none"}}}}}.Run(context.Background())
	if err != nil || len(rep.Datasets) != 0 {
		t.Errorf("a dataset the reader does not give is left as it is: %v %+v", err, rep)
	}
}

// wroKind is the kind of the source error in an error, empty when it holds none.
func wroKind(err error) string {
	if se, ok := SourceErrorOf(err); ok {
		return se.Kind
	}
	return ""
}

// [REQ-1800]
func TestWroTheOutcomeOfARunIsMadeOnceForEveryReader(t *testing.T) {
	report := RunReport{Datasets: []ReportDataset{{Dataset: "ds_racks", Unreadable: 12, Samples: SamplesOf([]LineSample{{Kind: "unreadable_line", Line: 3, Code: "natural_key_empty", Text: "natural_key_empty: the key is empty"}})},
		{Dataset: "ds_servers"}}}
	read := OutcomeOf(OutcomeInput{Over: true, Class: "config", Code: "source_auth_failed", Reason: "the source refused the credentials", Cause: "the source refused the credentials (auth_rejected, api.example.test:443, status 401)", Report: report})
	if read.End == nil || read.End.Cause == nil || !read.End.Cause.Shown || *read.End.Cause.Text == "" || *read.End.Cause.Code != "source_auth_failed" {
		t.Fatalf("%+v", read.End)
	}
	if len(read.Datasets) != 1 || read.Datasets[0].Dataset != "ds_racks" || read.Datasets[0].Unreadable != 12 {
		t.Errorf("the datasets with lines that could not be read: %+v", read.Datasets)
	}
	// a reader who may not read the words is told that there are some
	hidden := OutcomeOf(OutcomeInput{Over: true, Class: "config", Code: "source_auth_failed", Reason: "r", CauseHidden: true})
	if c := hidden.End.Cause; c == nil || c.Shown || c.Text != nil {
		t.Errorf("a cause that is not shown: %+v", c)
	}
	// a run that did not fail has no cause, and a run that is not over has no end
	if ok := OutcomeOf(OutcomeInput{Over: true, Code: "", Reason: ""}); ok.End == nil || ok.End.Cause != nil {
		t.Errorf("a run that did not fail: %+v", ok.End)
	}
	if going := OutcomeOf(OutcomeInput{}); going.End != nil {
		t.Errorf("a run that is going has an end: %+v", going.End)
	}
	// the same text as JSON as the contract names it, and the words go through the taking out of the secrets once more
	leak := OutcomeOf(OutcomeInput{Over: true, Class: "product", Code: "internal", Reason: "r", Cause: "failed with Authorization: Bearer " + wroToken + "-abc",
		Warnings: []OutcomeWarning{GraphCopyWarning("falkordb_query_failed", "ERR password="+wroToken)}})
	raw, err := json.Marshal(leak)
	if err != nil || strings.Contains(string(raw), wroToken) {
		t.Fatalf("%v: %s", err, raw)
	}
	if !strings.Contains(string(raw), `"warnings":[{"code":"graph_copy_failed","dataset":null,"cause":{"code":"falkordb_query_failed","text":`) {
		t.Errorf("the warning: %s", raw)
	}
	var back map[string]any
	if err := json.Unmarshal(raw, &back); err != nil || back["end"].(map[string]any)["cause"].(map[string]any)["shown"] != true {
		t.Errorf("%v %s", err, raw)
	}
}

// [REQ-1802]
func TestWroTheSamplesOfTheChunksOfAStreamRunAreOneListOfAtMostTen(t *testing.T) {
	line := func(n int) LineSample {
		return LineSample{Kind: "unreadable_line", Line: n, Code: "natural_key_empty", Text: "natural_key_empty"}
	}
	items := func(from, n int) []LineSample {
		var out []LineSample
		for i := 0; i < n; i++ {
			out = append(out, line(from+i))
		}
		return out
	}
	a := RunReport{Datasets: []ReportDataset{{Dataset: "ds_events", Unreadable: 7, Samples: SamplesOf(items(1, 7))}}}
	b := RunReport{Datasets: []ReportDataset{{Dataset: "ds_events", Unreadable: 6, Samples: SamplesOf(items(100, 6))}, {Dataset: "ds_other", Unreadable: 1, Samples: SamplesOf(items(5, 1))}}}
	got := MergeReports(a, b)
	if len(got.Datasets) != 2 {
		t.Fatalf("%+v", got.Datasets)
	}
	ev := got.Datasets[0]
	if ev.Dataset != "ds_events" || ev.Unreadable != 13 || ev.Samples == nil || ev.Samples.Count != MaxLineSamples || len(ev.Samples.Items) != MaxLineSamples {
		t.Fatalf("the merged dataset: %+v", ev)
	}
	// the earlier chunk keeps its seven lines in their order and the later one fills what is left
	if ev.Samples.Items[0].Line != 1 || ev.Samples.Items[6].Line != 7 || ev.Samples.Items[7].Line != 100 || ev.Samples.Items[9].Line != 102 {
		t.Errorf("the order of the samples: %+v", ev.Samples.Items)
	}
	if other := got.Datasets[1]; other.Samples == nil || other.Samples.Count != 1 {
		t.Errorf("a dataset only the later chunk has keeps its samples: %+v", other)
	}
	// a chunk that has none changes nothing, and the reports given are not changed
	if only := MergeReports(a, RunReport{Datasets: []ReportDataset{{Dataset: "ds_events", Unreadable: 1}}}); only.Datasets[0].Samples == nil || only.Datasets[0].Samples.Count != 7 {
		t.Errorf("%+v", only.Datasets[0].Samples)
	}
	if len(a.Datasets[0].Samples.Items) != 7 || len(b.Datasets[0].Samples.Items) != 6 {
		t.Error("a report that was given is changed")
	}
}

// [REQ-1811]
// A warning that is about one dataset has a place in the same outcome as the warning about the run: it names the dataset, its words are taken out of the shapes
// of a secret as every cause is, and a reader who may not read the words is told there are some.
func TestWroAWarningOfOneDatasetIsOneOfTheWarningsOfTheOutcome(t *testing.T) {
	out := OutcomeOf(OutcomeInput{Warnings: []OutcomeWarning{
		GraphCopyWarning("falkordb_unreachable", "no answer"),
		DatasetWarning("ds_racks", "example_reason", "some values were left out; password="+wroToken),
		WarningOf("example_reason", "ds_hosts", "example_reason", "", true),
	}})
	if len(out.Warnings) != 3 || out.Warnings[0].Dataset != nil || out.Warnings[1].Dataset == nil || *out.Warnings[1].Dataset != "ds_racks" {
		t.Fatalf("the warnings: %+v", out.Warnings)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), wroToken) || !strings.Contains(string(raw), `"dataset":"ds_racks"`) {
		t.Errorf("%s", raw)
	}
	if c := out.Warnings[2].Cause; c == nil || c.Shown || c.Text != nil {
		t.Errorf("the words of a reader who may not read them: %+v", c)
	}
}

// [REQ-1817] A temporary directory that cannot be written in is a setting of the server: its class is config, its code is its own, and the fixed words say what to give
// the server.
func TestWroATemporaryDirectoryThatCannotBeWrittenInIsAConfigWithAHint(t *testing.T) {
	err := kernel.Errorf(CodeTempDirUnwritable, "praxium cannot write in its temporary directory /x")
	class, code := ClassifyRunError(err)
	if class != EndConfig || code != "temp_dir_unwritable" {
		t.Errorf("class %s code %s", class, code)
	}
	if reason := RunErrorReason(err); !strings.Contains(reason, "TMPDIR") || !strings.Contains(reason, "emptyDir") {
		t.Errorf("the reason: %q", reason)
	}
}
