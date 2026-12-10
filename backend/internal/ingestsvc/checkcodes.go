package ingestsvc

import (
	"sort"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// DefinitionCheckCodes is every code a check of a source or a mapping gives, from the four tables of the checks (one document, the adapters, the new compile and a
// whole set), sorted by code. A screen finds them in errors[] of the answers that check a definition; the catalogue of error codes lists them (ADR-0225).
func DefinitionCheckCodes() []ingest.ErrorCode {
	out := ingest.ErrorCodes()
	out = append(out, ingest.AdapterErrorCodes()...)
	out = append(out, ingest.ScaleErrorCodes()...)
	out = append(out, ingest.SetErrorCodes()...)
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}
