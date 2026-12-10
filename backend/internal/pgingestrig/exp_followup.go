package pgingestrig

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// expFeeds is the feeds of the plan of the source of the setup, as the expansion is given them.
func ExpFeeds(s *RdfSetup) []ingest.ExpandFeed {
	return ingest.ExpandFeedsOf(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan})
}
