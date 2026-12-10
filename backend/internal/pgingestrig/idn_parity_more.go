package pgingestrig

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// idnDsFetcher gives the old pipeline the rows of each dataset of the step that is on.
type IdnDsFetcher struct{ Text map[string]string }

func (f *IdnDsFetcher) Fetch(_ context.Context, _ string, ds ingest.Dataset) (ingest.Capture, error) {
	text := f.Text[ds.ID]
	return ingest.Capture{Dataset: ds.ID, Data: []byte(text), Hash: kernel.HashBytes([]byte(text)).String(), Complete: true}, nil
}
