package ingest

import (
	"context"
	"errors"
	"iter"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The read port of the new ingestion flow (ADR-0086). A source gives one dataset as a stream of pages, a page being a
// bundle of rows, so that whoever reads holds one page and never the whole dataset. An adapter (a file, an HTTP API,
// a database) stands on this port; the pipeline never opens a source itself.

// The starting values of the size of a page and of a dataset (ingestion-at-scale.md 3, P2, and 8, decision 12). They
// are values of the product to be measured, and a caller may give its own in PageOptions.
const (
	DefaultPageRows       = 10_000
	DefaultPageBytes      = 8 << 20
	DefaultDatasetRowsMax = 50_000_000
)

// PageOptions are the sizes a reader cuts pages by. A zero value is the default.
type PageOptions struct {
	// MaxRows and MaxBytes cut a page at the row count or the size of the cells, whichever it reaches first. A single
	// row larger than MaxBytes is a page of its own.
	MaxRows  int
	MaxBytes int
	// MaxDatasetRows is the most data rows a dataset may have. A dataset that goes over it is cut off and the last page
	// says it is not complete.
	MaxDatasetRows int
	// Resume is the token of the page after which to go on. It is opaque and only the source reads it; a reader that
	// cannot go on from a token reads from the first page and ignores it.
	Resume []byte
	// Since is the value an incremental dataset is asked for the rows after: the source gives only the rows whose cursor column is past it
	// (REQ-124). It is the value to ask with already (the overlap is taken off), and a reader that does not read after a value does not
	// have to: the intake reads what comes as what was seen and not as the whole dataset.
	Since string
}

// WithDefaults gives the options with the default for every value that is not set.
func (o PageOptions) WithDefaults() PageOptions {
	if o.MaxRows <= 0 {
		o.MaxRows = DefaultPageRows
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultPageBytes
	}
	if o.MaxDatasetRows <= 0 {
		o.MaxDatasetRows = DefaultDatasetRowsMax
	}
	return o
}

// Completeness says how much of the dataset was read. It is the last page's to give, and it is one of three (Coverage): the
// whole dataset (Complete), only what the source showed (SeenOnly: what is shown is true, but a record that is not shown may
// still be there), or not all of it (neither: a read that stopped at a limit or at an error of the source, and the reason says
// which). SeenOnly is for a source that cannot tell whole from part, and it is only meant with Complete false, so that code
// that asks only Complete takes it for not complete, which is the safe reading. A value that says both is not one a reader may
// give: the receiving refuses it (Check), and Coverage reads it as incomplete. No reader of this build gives SeenOnly yet.
type Completeness struct {
	Complete bool
	Reason   string
	SeenOnly bool
	// NotSent is how many values of the steps before a request could not take, for each reason (a fixed text, never the value): the dataset is
	// not what the source has, and the run tells it as a warning of the dataset (NotSentWarning).
	NotSent []NotSent
	// RateReduced is set when the source answered 429 or 503 while the dataset was read, so that the rest of the read went slower (ADR-0239, ADR-0261): the
	// run tells it as a warning of the dataset (RateReducedWarning). The dataset is no less complete for it.
	RateReduced *RateReduced
}

// RateReduced is what a read tells of a source that asked it to slow down: the status of the first answer that did (429 or 503), how many answers of 429 or 503
// there were, how long the read waited before it sent the request again, and what the rate of the host was before and after. The numbers are the host's
// (ADR-0239): the smallest settings of the reads that go on at it. A rate of 0 is no limit on the requests a second. It holds no text of the source.
type RateReduced struct {
	Status                int     `json:"status"`
	Answers               int     `json:"answers"`
	WaitedSeconds         int     `json:"waited_seconds,omitempty"`
	RequestsPerSecondFrom float64 `json:"requests_per_second_from,omitempty"`
	RequestsPerSecondTo   float64 `json:"requests_per_second_to,omitempty"`
	ConcurrentFrom        int     `json:"concurrent_from,omitempty"`
	ConcurrentTo          int     `json:"concurrent_to,omitempty"`
}

// NotSent is a number of values that a request did not take, with the fixed words of why. The words never hold a value.
type NotSent struct {
	Count  int    `json:"count"`
	Reason string `json:"reason"`
}

// Coverage is how much of a dataset a read gave, and so what the comparison with the raw records may count (ADR-0102).
type Coverage string

// The three coverages. A complete read shows every record the source has, so a record that is not shown is absent. A read of
// what is seen shows true records, and a record that is not shown is neither counted absent nor closed. An incomplete read
// is left out whole: not even the rows that changed are used.
const (
	CoverageComplete   Coverage = "complete"
	CoverageSeenOnly   Coverage = "seen_only"
	CoverageIncomplete Coverage = "incomplete"
)

// Valid says whether the coverage is one of the three.
func (c Coverage) Valid() bool {
	return c == CoverageComplete || c == CoverageSeenOnly || c == CoverageIncomplete
}

// Check refuses a completeness that says both whole and only what was seen: the two do not go together, and neither is the
// safer reading to take for the reader's word, so the receiving does not guess.
func (c Completeness) Check() error {
	if c.Complete && c.SeenOnly {
		return kernel.Errorf(kernel.CodeInvalidValue, "the end of a dataset says that it was read whole and that only what was seen was read: it is one of the two")
	}
	return nil
}

// Coverage is the coverage the completeness says. A value that says both (see Check) is read as incomplete, the reading that
// counts nothing that is not shown.
func (c Completeness) Coverage() Coverage {
	switch {
	case c.Complete && c.SeenOnly:
		return CoverageIncomplete
	case c.Complete:
		return CoverageComplete
	case c.SeenOnly:
		return CoverageSeenOnly
	}
	return CoverageIncomplete
}

// Shape is what the first page of a table with a header says about the header: the declared columns it lacks, the
// names no column reads, the names it read and a hint at why the header may not be the one meant. A header that lacks
// a column is a changed shape: that dataset has no rows and is not used (ingestion.md 9.1).
type Shape struct {
	Missing []string
	Extra   []string
	Header  []string
	Hint    string
}

// Page is one bundle of the rows of a dataset. The rows are the lines that gave a natural key; Unreadable are the lines
// that did not, and Skipped counts the lines passed over on purpose. Token is what the source needs to go on after this
// page, kept with the page and never read by anyone else. Only the last page has Last and End.
type Page struct {
	Dataset    string
	No         int
	Rows       []Row
	Unreadable []Unreadable
	Skipped    map[string]int
	// Shape is set on the first page of a table that has a header.
	Shape *Shape
	// Bytes is the size of the cells of the rows, the measure MaxBytes cuts by.
	Bytes int
	Token []byte
	Last  bool
	End   Completeness
}

// Received is every line of the page that was a data line, read or not.
func (p Page) Received() int { return len(p.Rows) + len(p.Unreadable) }

// PageReader is the read port of the sources. It has no method that writes to the source (ingestion.md 3.2).
//
// ReadPages gives the dataset as a sequence of pages: the caller holds one page at a time, and a page is not given again.
// The sequence ends with a page that has Last set, whose End says whether the whole dataset was read; an error ends it at
// once, and an error with the code not_found says the dataset is not given this time, which is no failure. The caller
// stops by leaving the loop, and the reader closes what it has open then. It looks at the context between pages.
//
// Check is the connection check: it reads the first page for real, so that it tells what the sources's setting and
// access give and not only that a connection opens (ADR-0086). CheckFirstPage is the one way to make it.
type PageReader interface {
	ReadPages(ctx context.Context, source string, dataset Dataset, opts PageOptions) iter.Seq2[Page, error]
	Check(ctx context.Context, source string, dataset Dataset) CheckResult
}

// CheckKind is how a check came out: it worked, or the setting is wrong (the person fixes it and no retry helps), or
// the trouble is passing (a retry may help), or the product is at fault.
type CheckKind string

const (
	CheckOK        CheckKind = "ok"
	CheckConfig    CheckKind = "config"
	CheckTransient CheckKind = "transient"
	CheckProduct   CheckKind = "product"
)

// CheckResult is what a connection check found: the kind, the words for the person and the rows of the first page.
// Steps is the same told item by item (the connection, the sign-in, the right to read, the first page) for a reader
// that can say which step it was; a reader that cannot leaves it empty.
type CheckResult struct {
	Kind    CheckKind
	Message string
	Rows    int
	Steps   []CheckStep
	// Notes are things the person should know that are no failure and no step (the data goes without encryption, the
	// certificate that is pinned is accepted after it has expired). They go with a result of any kind.
	Notes []CheckNote
	// Cert is the certificate the server presented, set when the check failed because the certificate could not be
	// verified or is not one of the pins. It is there so that a person who is allowed to change the connection can compare it
	// with what the owner of the server gave them and pin it. The texts of it are the server's own, cut and cleaned.
	Cert *CertSummary
}

// The codes of the notes of a check.
const (
	// NotePlaintext says the connection uses no TLS: the credentials and the data cross the network as they are.
	NotePlaintext = "source.plaintext_transport"
	// NotePinExpiry says a certificate that is pinned is accepted whatever its dates are.
	NotePinExpiry = "source.pin_expiry_ignored"
	// NoteWriteAccess says the account of the source has a right to write (REQ-111, REQ-671): a source is only read, and the account
	// should be one that can only read. The words say how many tables.
	NoteWriteAccess = "source.write_privilege"
	// NoteWriteUnknown says the account could not be asked what it may write, so nothing is known of it.
	NoteWriteUnknown = "source.write_privilege_unknown"
)

// CheckNote is a thing a check tells that is not a failure: a closed code and the words for it.
type CheckNote struct {
	Code    string
	Message string
}

// CertSummary is the certificate a server presented, in words that are safe to show (the server's own words, cut and with
// the control and formatting characters taken out). SPKISHA256 is the pin of it: what tls.pins takes to accept it. The words
// were written by the server, so a screen shows them as text and always escapes them; Truncated says that something was cut.
type CertSummary struct {
	Subject    string
	Issuer     string
	SANs       []string
	SANsMore   int
	NotBefore  time.Time
	NotAfter   time.Time
	SPKISHA256 string
	Truncated  bool
}

// CheckStep is one item of a check: its name (a closed phrase of the reader's), how it came out and the words for it.
type CheckStep struct {
	Name    string
	Kind    CheckKind
	Message string
}

// CheckFirstPage makes the check of a reader by reading its first page and stopping.
func CheckFirstPage(ctx context.Context, r PageReader, source string, ds Dataset) CheckResult {
	for page, err := range r.ReadPages(ctx, source, ds, PageOptions{}) {
		if err != nil {
			return CheckResult{Kind: ClassifyCheckError(err), Message: plainMessage(err)}
		}
		return firstPageResult(page)
	}
	return CheckResult{Kind: CheckProduct, Message: "the reader gave no page"}
}

func firstPageResult(p Page) CheckResult {
	rows := p.Received()
	if p.Shape != nil && len(p.Shape.Missing) > 0 {
		return CheckResult{Kind: CheckConfig, Message: shapeReason(Table{Missing: p.Shape.Missing, Header: p.Shape.Header, Hint: p.Shape.Hint})}
	}
	if p.Last && !p.End.Complete {
		return CheckResult{Kind: CheckTransient, Message: p.End.Reason, Rows: rows}
	}
	return CheckResult{Kind: CheckOK, Message: "the first page was read: " + itoa(rows) + " rows", Rows: rows}
}

// ClassifyCheckError says which kind of trouble an error of a read is. A deadline or an error that says it is passing
// is transient; a refusal of the setting (an invalid value, a missing or unsupported thing, a write to a real system)
// is the setting's; anything else is the product's. An error an adapter made as a SourceError says its class itself.
func ClassifyCheckError(err error) CheckKind {
	if se, ok := SourceErrorOf(err); ok {
		return se.Class
	}
	var passing interface{ Temporary() bool }
	var late interface{ Timeout() bool }
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &late) && late.Timeout(), errors.As(err, &passing) && passing.Temporary():
		return CheckTransient
	}
	switch kernel.CodeOf(err) {
	case kernel.CodeInvalidValue, kernel.CodeNotFound, kernel.CodeUnsupported, kernel.CodeReadOnlyViolation, kernel.CodeConflict:
		return CheckConfig
	}
	return CheckProduct
}
