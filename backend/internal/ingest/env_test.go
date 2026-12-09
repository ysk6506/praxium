package ingest

import (
	"context"
	"strings"
	"testing"
)

// The tests of the ingestion envelope (REQ-123). The names of the tests and of their helpers start with env.

const envDoc = `{"envelope_version":"1","source_id":"src_inventory","dataset_id":"ds_servers","capture_id":"cap_0007","mode":"full","capture_complete":true,
"expected_count":3,"received_count":3,"records":[
 {"kind":"added","natural_key":"srv-0417","seq":41,"body":{"hostname":"srv-0417","rack":"r-12"}},
 {"kind":"modified","natural_key":"srv-0418","seq":42,"body":{"hostname":"srv-0418","rack":"r-13"}},
 {"kind":"deleted","natural_key":"srv-0419","seq":43,"body":{}}]}`

var envDataset = Dataset{ID: "ds_servers", NaturalKey: []string{"hostname"}, Columns: []Column{{Name: "hostname"}, {Name: "rack"}}}

func envPages(t *testing.T, env Envelope, ds Dataset, opts PageOptions) []Page {
	t.Helper()
	var pages []Page
	for p, err := range (EnvelopeReader{Envelope: env}).ReadPages(context.Background(), env.SourceID, ds, opts) {
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, p)
	}
	return pages
}

// [REQ-123]
func TestEnvTheEnvelopeIsReadAsThePagesOfItsDatasetAndADeletedRecordIsCountedAsALineNotRead(t *testing.T) {
	env, err := ParseEnvelope(strings.NewReader(envDoc), 0)
	if err != nil {
		t.Fatal(err)
	}
	pages := envPages(t, env, envDataset, PageOptions{})
	if len(pages) != 1 || !pages[0].Last || !pages[0].End.Complete {
		t.Fatalf("pages %+v", pages)
	}
	rows := pages[0].Rows
	if len(rows) != 2 || rows[0].Key != "srv-0417" || rows[0].Fields["rack"] != "r-12" || rows[1].Fields["hostname"] != "srv-0418" {
		t.Fatalf("rows %+v", rows)
	}
	if u := pages[0].Unreadable; len(u) != 1 || u[0].Reason != ReasonDeletedRecord || u[0].Line != 43 {
		t.Fatalf("the deleted record is %+v", u)
	}
	if got := pages[0].Received(); got != 3 {
		t.Fatalf("the page received %d lines, wanted 3: every record is accounted for", got)
	}
}

// [REQ-123]
func TestEnvAnEnvelopeIsCutIntoPagesAndOnlyTheLastHasTheEnd(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"envelope_version":"1","source_id":"src_inventory","dataset_id":"ds_servers","capture_id":"cap_1","mode":"full","capture_complete":true,"records":[`)
	for i := 0; i < 5; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"kind":"added","seq":` + itoa(i+1) + `,"body":{"hostname":"h` + itoa(i) + `","rack":"r"}}`)
	}
	sb.WriteString(`]}`)
	env, err := ParseEnvelope(strings.NewReader(sb.String()), 0)
	if err != nil {
		t.Fatal(err)
	}
	pages := envPages(t, env, envDataset, PageOptions{MaxRows: 2})
	if len(pages) != 3 {
		t.Fatalf("%d pages, wanted 3", len(pages))
	}
	for i, p := range pages {
		if p.No != i || p.Last != (i == 2) || (i < 2 && len(p.Rows) != 2) {
			t.Errorf("page %d: no %d, last %v, %d rows", i, p.No, p.Last, len(p.Rows))
		}
	}
}

// [REQ-123]
func TestEnvAnEnvelopeThatIsNotOfTheFormIsRefusedAndAClaimOfBeingCompleteIsNotTakenWhole(t *testing.T) {
	for name, doc := range map[string]string{
		"a version that is not read": strings.Replace(envDoc, `"envelope_version":"1"`, `"envelope_version":"9"`, 1),
		"a capture that is no id":    strings.Replace(envDoc, `cap_0007`, `a b`, 1),
		"a mode that is none":        strings.Replace(envDoc, `"mode":"full"`, `"mode":"some"`, 1),
		"a kind that is none":        strings.Replace(envDoc, `"kind":"added"`, `"kind":"moved"`, 1),
		"not JSON":                   `[1]`,
		"two values":                 envDoc + envDoc,
	} {
		if _, err := ParseEnvelope(strings.NewReader(doc), 0); err == nil {
			t.Errorf("%s was read", name)
		}
	}
	if _, err := ParseEnvelope(strings.NewReader(envDoc), 50); err == nil {
		t.Error("an envelope longer than the limit was read")
	}
	env, _ := ParseEnvelope(strings.NewReader(envDoc), 0)
	two := 2
	env.ExpectedCount = &two
	if c := env.Coverage(); c.Complete || c.Reason == "" {
		t.Errorf("an envelope whose count is not its records is %+v", c)
	}
	env.ExpectedCount = nil
	env.Mode = EnvelopeDelta
	if c := env.Coverage(); c.Complete || !c.SeenOnly || c.Coverage() != CoverageSeenOnly {
		t.Errorf("an envelope of some records is %+v", c)
	}
	env.Mode, env.CaptureComplete = EnvelopeFull, false
	if c := env.Coverage(); c.Complete || c.SeenOnly || c.Coverage() != CoverageIncomplete {
		t.Errorf("an envelope that does not say it is complete is %+v", c)
	}
}

// [REQ-123]
func TestEnvARecordWhoseNaturalKeyIsNotTheOneItsBodyMakesIsNotReadAndAnotherDatasetIsNotGiven(t *testing.T) {
	env, _ := ParseEnvelope(strings.NewReader(strings.Replace(envDoc, `"natural_key":"srv-0417"`, `"natural_key":"srv-9999"`, 1)), 0)
	pages := envPages(t, env, envDataset, PageOptions{})
	if len(pages[0].Rows) != 1 || len(pages[0].Unreadable) != 2 || pages[0].Unreadable[0].Reason != "natural_key_differs" {
		t.Fatalf("rows %d, unreadable %+v", len(pages[0].Rows), pages[0].Unreadable)
	}
	for _, err := range (EnvelopeReader{Envelope: env}).ReadPages(context.Background(), env.SourceID, Dataset{ID: "ds_other"}, PageOptions{}) {
		if err == nil || !strings.Contains(err.Error(), "ds_other") {
			t.Fatalf("a dataset the envelope does not hold: %v", err)
		}
	}
}
