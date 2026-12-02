package ingestsvc

import (
	"context"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What the service gives a reader of the record problems of a source of a KG (ADR-0148 decision 10, ADR-0154): the problems the records of
// the source have now, a page at a time. A problem holds values of the source (the key, the words of the reason), so the route that gives
// them asks the role that reads the KG, not the one that reads the runs.

// RecordProblem is a problem a record of a source has; ProblemQuery picks a page of them, ProblemPage is the page and ProblemPlace where a
// page ends (core.ingest's).
type (
	RecordProblem = ingest.RecordProblem
	ProblemQuery  = ingest.ProblemQuery
	ProblemPage   = ingest.ProblemPage
	ProblemPlace  = ingest.ProblemPlace
)

// MaxProblemPage is the most problems a page holds.
const MaxProblemPage = ingest.MaxProblemPage

// ProblemKinds is the closed list of the kinds of problem.
func ProblemKinds() []string { return ingest.RecordProblemKinds() }

// KeyText is a natural key as a person reads it, its parts joined with |.
func KeyText(key string) string { return ingest.KeyText(key) }

// RecordProblems reads a page of the problems the records of a source of a KG have now. The KG is its id, its name or main; one that is
// not there is graph.CodeKGNotFound. A source that is neither in the definitions nor put to the KG is not found (kernel.CodeNotFound); one
// in the definitions that is not put to the KG has no problem there (an empty page, counted as 0), and one put to the KG that the
// definitions do not have any more still has the problems its records left.
func (s *Service) RecordProblems(ctx context.Context, kgRef, source string, q ProblemQuery) (ProblemPage, error) {
	if err := q.Validate(); err != nil {
		return ProblemPage{}, err
	}
	kg, err := s.cfg.KGs.GetKG(ctx, kgRef)
	if err != nil {
		return ProblemPage{}, err
	}
	page, err := s.cfg.Store.ReadSourceProblems(ctx, kg.ID, source, q)
	if err != nil || page.Attached {
		return page, err
	}
	defined, err := s.defined(ctx)
	if err != nil {
		return ProblemPage{}, err
	}
	if !slices.ContainsFunc(defined, func(src ingest.Source) bool { return src.ID == source }) {
		return ProblemPage{}, kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q with a mapping and the KG has none put to it", source)
	}
	if q.Count {
		page.Total = 0
	}
	return page, nil
}
