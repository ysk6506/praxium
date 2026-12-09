package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"iter"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The ingestion envelope (ingestion.md 6.1, REQ-123): the public form in which something outside the product sends the records of a
// dataset. A collector of a source's owner sends it to the entrance of the envelopes, and a webhook of the kind records receives one in its
// body. Both come to the same place: the envelope is read as the pages of its dataset (EnvelopeReader), and the run that reads them is
// any other run of the flow, with the same runner and the same safeguards (REQ-224).

// The version of the envelope and the limits of what one envelope holds.
const (
	EnvelopeVersion = "1"
	// MaxEnvelopeRecords is the most records one envelope has. A collector with more sends more envelopes.
	MaxEnvelopeRecords = 100_000
	// MaxEnvelopeBytes is the most bytes of the body of one envelope that the entrance of the envelopes reads.
	MaxEnvelopeBytes = 8 << 20
)

// The modes of an envelope: what the records of it are of the dataset.
const (
	// EnvelopeFull is the whole dataset: a record of the dataset that is not in it is gone, when the envelope says it is complete.
	EnvelopeFull = "full"
	// EnvelopeDelta and EnvelopeStream are some records of the dataset: what is not in them is not said to be gone.
	EnvelopeDelta  = "delta"
	EnvelopeStream = "stream"
)

// The kinds of a record of an envelope.
const (
	RecordAdded    = "added"
	RecordModified = "modified"
	RecordDeleted  = "deleted"
)

// ReasonDeletedRecord is why a record of the kind deleted is left out: the flow learns of a record that is gone from a whole read of
// its dataset, not from a record that says so. It is counted as a line that was not read and shows in the problems of the records.
const ReasonDeletedRecord = "deleted_record_not_handled"

// Envelope is the envelope as it is sent. Only the fields the product reads are here; the others of the design (the collector and its
// version, the times, the redaction, the hash of the body) are read and left alone.
type Envelope struct {
	EnvelopeVersion string `json:"envelope_version"`
	SourceID        string `json:"source_id"`
	DatasetID       string `json:"dataset_id"`
	// Preset is read and not used.
	Preset string `json:"preset,omitempty"`
	// CaptureID is the key of one capture: sent again, it is received once (REQ-224).
	CaptureID        string `json:"capture_id"`
	Mode             string `json:"mode"`
	CollectorID      string `json:"collector_id,omitempty"`
	CollectorVersion string `json:"collector_version,omitempty"`
	// CaptureComplete says the collector read the dataset to its end; ExpectedCount and ReceivedCount are the counts it says it had. The
	// product does not take the word alone (Coverage).
	CaptureComplete bool             `json:"capture_complete"`
	ExpectedCount   *int             `json:"expected_count,omitempty"`
	ReceivedCount   *int             `json:"received_count,omitempty"`
	Records         []EnvelopeRecord `json:"records"`
}

// EnvelopeRecord is one record of an envelope. Body is read as the line of a file of JSON lines is: the columns of the dataset take their
// values from it by their paths (a column with no path reads the field of its name).
type EnvelopeRecord struct {
	Kind       string          `json:"kind"`
	NaturalKey string          `json:"natural_key,omitempty"`
	SourceTime string          `json:"source_time,omitempty"`
	Seq        int64           `json:"seq"`
	Body       json.RawMessage `json:"body"`
}

// ParseEnvelope reads an envelope from at most limit bytes, and checks its form (not its dataset: Reader does that). A body that is not
// JSON of this form, or that has more than the limit, is refused with the code invalid_value.
func ParseEnvelope(r io.Reader, limit int64) (Envelope, error) {
	if limit <= 0 {
		limit = MaxEnvelopeBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return Envelope{}, kernel.Wrap(kernel.CodeInvalidValue, err, "the envelope could not be read")
	}
	if int64(len(data)) > limit {
		return Envelope{}, kernel.Errorf(kernel.CodeInvalidValue, "the envelope is longer than %d bytes", limit)
	}
	var env Envelope
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&env); err != nil || dec.More() {
		return Envelope{}, kernel.Errorf(kernel.CodeInvalidValue, "the envelope is not one JSON object of the form of an envelope")
	}
	return env, env.Check()
}

// Deleted is how many records of the envelope are of the kind deleted, which the flow does not take.
func (e Envelope) Deleted() int {
	n := 0
	for _, r := range e.Records {
		if r.Kind == RecordDeleted {
			n++
		}
	}
	return n
}

// Check says whether the envelope has its form.
func (e Envelope) Check() error {
	switch {
	case e.EnvelopeVersion != EnvelopeVersion:
		return kernel.Errorf(kernel.CodeInvalidValue, "the envelope_version is %q, and the version this server reads is %q", clip(e.EnvelopeVersion, idClipAt), EnvelopeVersion)
	case !ValidID(e.SourceID):
		return kernel.Errorf(kernel.CodeInvalidValue, "the source_id of the envelope is not an id")
	case !ValidID(e.DatasetID):
		return kernel.Errorf(kernel.CodeInvalidValue, "the dataset_id of the envelope is not an id")
	case !ValidID(e.CaptureID):
		return kernel.Errorf(kernel.CodeInvalidValue, "the capture_id of the envelope is not an id: it keeps the same capture from being received twice")
	case e.Mode != EnvelopeFull && e.Mode != EnvelopeDelta && e.Mode != EnvelopeStream:
		return kernel.Errorf(kernel.CodeInvalidValue, "the mode of the envelope is %q, none of full, delta and stream", clip(e.Mode, idClipAt))
	case len(e.Records) > MaxEnvelopeRecords:
		return kernel.Errorf(kernel.CodeInvalidValue, "the envelope has %d records, and one has at most %d", len(e.Records), MaxEnvelopeRecords)
	}
	for i, r := range e.Records {
		switch r.Kind {
		case RecordAdded, RecordModified, RecordDeleted:
		default:
			return kernel.Errorf(kernel.CodeInvalidValue, "the record %d of the envelope has the kind %q, none of added, modified and deleted", i, clip(r.Kind, idClipAt))
		}
	}
	return nil
}

// Coverage is how much of the dataset the envelope says it read, which the product does not take whole: an envelope of the whole dataset that
// says it is complete is complete only when its counts say the same as its records; one that does not say it is complete is not, and an
// envelope of some records (delta, stream) shows true records and says nothing of the others.
func (e Envelope) Coverage() Completeness {
	switch {
	case e.Mode != EnvelopeFull:
		return Completeness{SeenOnly: true, Reason: "the envelope is some records of the dataset (" + e.Mode + ")"}
	case !e.CaptureComplete:
		return Completeness{Reason: "the collector says the capture did not reach the end of the dataset"}
	case e.ExpectedCount != nil && *e.ExpectedCount != len(e.Records):
		return Completeness{Reason: "the collector expected " + itoa(*e.ExpectedCount) + " records and the envelope has " + itoa(len(e.Records))}
	case e.ReceivedCount != nil && *e.ReceivedCount != len(e.Records):
		return Completeness{Reason: "the collector says it received " + itoa(*e.ReceivedCount) + " records and the envelope has " + itoa(len(e.Records))}
	}
	return Completeness{Complete: true}
}

// EnvelopeReader is the PageReader of a run over the records of one envelope: the dataset the envelope names, as the pages of rows, the
// way the reader of any source gives them. A dataset it does not hold is not given (not_found, which says no more than that).
type EnvelopeReader struct {
	Envelope Envelope
}

// ReadPages implements PageReader.
func (r EnvelopeReader) ReadPages(ctx context.Context, source string, ds Dataset, opts PageOptions) iter.Seq2[Page, error] {
	return func(yield func(Page, error) bool) {
		if source != r.Envelope.SourceID || ds.ID != r.Envelope.DatasetID {
			yield(Page{}, kernel.Errorf(kernel.CodeNotFound, "the envelope holds no dataset %s of the source %s", ds.ID, source))
			return
		}
		opts = opts.WithDefaults()
		ds = readByName(ds)
		page := Page{Dataset: ds.ID}
		var table Table
		count := 0
		flush := func() Page {
			p := page
			p.Rows, p.Unreadable = table.Rows, table.Unreadable
			p.Bytes = rowsBytes(table.Rows)
			p.Skipped = table.Skipped
			page = Page{Dataset: ds.ID, No: p.No + 1}
			table, count = Table{}, 0
			return p
		}
		for i, rec := range r.Envelope.Records {
			if err := ctx.Err(); err != nil {
				yield(Page{}, err)
				return
			}
			if count >= opts.MaxRows {
				if !yield(flush(), nil) {
					return
				}
			}
			count++
			addEnvelopeRecord(&table, ds, i, rec)
		}
		last := flush()
		last.Last, last.End = true, r.Envelope.Coverage()
		yield(last, nil)
	}
}

// addEnvelopeRecord reads the record at index i of an envelope into the table: a record that is gone is not read, a body that is not a record
// of the dataset is unreadable, and a natural key that is not the one of the body is a problem of the record.
func addEnvelopeRecord(table *Table, ds Dataset, i int, rec EnvelopeRecord) {
	line := int(rec.Seq)
	if rec.Seq <= 0 {
		line = i + 1
	}
	if rec.Kind == RecordDeleted {
		table.Unreadable = append(table.Unreadable, Unreadable{Line: line, Reason: ReasonDeletedRecord})
		return
	}
	before := len(table.Rows)
	table.jsonLine(ds, line, bytes.TrimSpace(rec.Body))
	if len(table.Rows) > before && rec.NaturalKey != "" && table.Rows[before].Key != rec.NaturalKey && KeyText(table.Rows[before].Key) != rec.NaturalKey {
		table.Rows = table.Rows[:before]
		table.Unreadable = append(table.Unreadable, Unreadable{Line: line, Reason: "natural_key_differs"})
	}
}

// Check implements PageReader: an envelope is not a connection, so its check is that it holds the dataset.
func (r EnvelopeReader) Check(_ context.Context, source string, ds Dataset) CheckResult {
	if source != r.Envelope.SourceID || ds.ID != r.Envelope.DatasetID {
		return CheckResult{Kind: CheckConfig, Message: "the envelope holds no dataset " + ds.ID}
	}
	return CheckResult{Kind: CheckOK, Message: "the envelope has " + itoa(len(r.Envelope.Records)) + " records", Rows: len(r.Envelope.Records)}
}

// readByName gives a dataset whose columns that have no path read the field of their name: the body of a record of an envelope is not a
// file whose layout the definition had to say.
func readByName(ds Dataset) Dataset {
	cols := make([]Column, len(ds.Columns))
	for i, c := range ds.Columns {
		if len(c.Paths) == 0 {
			c.Paths = []string{c.Name}
		}
		cols[i] = c
	}
	ds.Columns = cols
	return ds
}
