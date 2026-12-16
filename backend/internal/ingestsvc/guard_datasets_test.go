package ingestsvc

import (
	"slices"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-1425]
func TestDatasetsByCoverageNamesTheLeftOutAndTheSeenOnlyDatasets(t *testing.T) {
	ds := []ingest.ReportDataset{
		{Dataset: "racks", Coverage: string(ingest.CoverageIncomplete)},
		{Dataset: "servers", Coverage: string(ingest.CoverageSeenOnly)},
		{Dataset: "hosts", Coverage: "complete"},
		{Dataset: "vms", Coverage: string(ingest.CoverageIncomplete)},
	}
	left, seen := DatasetsByCoverage(ds)
	if !slices.Equal(left, []string{"racks", "vms"}) || !slices.Equal(seen, []string{"servers"}) {
		t.Fatalf("left out %v, seen only %v; want [racks vms] and [servers]", left, seen)
	}
	if l, s := DatasetsByCoverage(nil); l != nil || s != nil {
		t.Fatalf("no datasets named %v and %v; want none", l, s)
	}
}
