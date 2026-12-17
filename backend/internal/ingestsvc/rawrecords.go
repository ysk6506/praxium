package ingestsvc

import (
	"context"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What the service gives a reader of the raw records of a dataset (ADR-0256): a page of the records the KG keeps and the declaration of the dataset that names
// their cells. The service does not mask: the reader's level is the route's to judge, and it asks the declaration (ingest.Dataset.ColumnMask) for each column.

// RawRecordPage and RawRecordQuery are the page and the query of the store (core.ingest's).
type (
	RawRecordPage  = ingest.RawRecordPage
	RawRecordQuery = ingest.RawRecordQuery
)

// MaxRawPage is the most records a page holds.
const MaxRawPage = ingest.MaxRawPage

// RawRecords is a page of the raw records and the dataset as the definitions declare it now.
type RawRecords struct {
	ingest.RawRecordPage
	Dataset ingest.Dataset
}

// RawRecords reads a page of the raw records of a dataset of a source of a KG. The KG is its id, its name or main; one that is not there is
// graph.CodeKGNotFound. A source or a dataset the definitions do not have is not found (kernel.CodeNotFound), and so is a dataset the source has that the
// KG has not received yet.
func (s *Service) RawRecords(ctx context.Context, kgRef, source string, q RawRecordQuery) (RawRecords, error) {
	if err := q.Validate(); err != nil {
		return RawRecords{}, err
	}
	kg, err := s.cfg.KGs.GetKG(ctx, kgRef)
	if err != nil {
		return RawRecords{}, err
	}
	defined, err := s.defined(ctx)
	if err != nil {
		return RawRecords{}, err
	}
	i := slices.IndexFunc(defined, func(src ingest.Source) bool { return src.ID == source })
	if i < 0 {
		return RawRecords{}, kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q", source)
	}
	j := slices.IndexFunc(defined[i].Datasets, func(d ingest.Dataset) bool { return d.ID == q.Dataset })
	if j < 0 {
		return RawRecords{}, kernel.Errorf(kernel.CodeNotFound, "the source %q has no dataset %q", source, q.Dataset)
	}
	page, err := s.cfg.Store.ReadRawRecords(ctx, kg.ID, source, q)
	if err != nil {
		return RawRecords{}, err
	}
	if !page.Attached {
		return RawRecords{}, kernel.Errorf(kernel.CodeNotFound, "the KG has not received the dataset %q of the source %q", q.Dataset, source)
	}
	return RawRecords{RawRecordPage: page, Dataset: defined[i].Datasets[j]}, nil
}
