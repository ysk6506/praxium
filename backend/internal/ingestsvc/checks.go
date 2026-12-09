package ingestsvc

import "github.com/ysk6506/praxium/backend/internal/ingest"

// What a check of a source says, as the layers above the service name it (the REST routes of the check and the introspection, REQ-491):
// the types and words of core.ingest that they may not import themselves.
type (
	// CheckResult is how the check of one dataset came out: a kind, a message, the steps and the notes.
	CheckResult = ingest.CheckResult
	// CheckKind is how a check came out: ok, config, transient or product.
	CheckKind = ingest.CheckKind
	// CheckStep is one step of a check.
	CheckStep = ingest.CheckStep
	// CheckNote is something a person should know that is no failure.
	CheckNote = ingest.CheckNote
)

const (
	// CheckOK is a check that worked.
	CheckOK = ingest.CheckOK
	// NoteWriteAccess is the note that the account of a source may write.
	NoteWriteAccess = ingest.NoteWriteAccess
	// DefaultPreviewRows is how many rows a sample has when the request names no number.
	DefaultPreviewRows = ingest.DefaultPreviewRows
	// MaxPreviewRows is the most rows a sample may have.
	MaxPreviewRows = ingest.MaxPreviewRows
)
