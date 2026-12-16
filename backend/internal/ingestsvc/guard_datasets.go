package ingestsvc

import "github.com/ysk6506/praxium/backend/internal/ingest"

// DatasetsByCoverage is the ids of the datasets of a run report that were left out (coverage incomplete) and that were read only for what
// was seen (coverage seen_only), for the datasets the reason incomplete of the safeguards names (ADR-0238). A dataset that was not given at
// all has no line in the report and is not named.
func DatasetsByCoverage(datasets []ingest.ReportDataset) (leftOut, seenOnly []string) {
	for _, d := range datasets {
		switch ingest.Coverage(d.Coverage) {
		case ingest.CoverageIncomplete:
			leftOut = append(leftOut, d.Dataset)
		case ingest.CoverageSeenOnly:
			seenOnly = append(seenOnly, d.Dataset)
		}
	}
	return leftOut, seenOnly
}
