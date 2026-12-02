package pgingest

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests that hold the steps of the new flow to what the old pipeline gave for the same captures, with what it gave frozen (ADR-0131,
// decision 5 of the design lead): each was a test that ran the old pipeline (ingest.Runner) beside the new flow and held the two to each
// other. The old pipeline's side was written once as the digests below, from the same lines the old tests compared, so the comparison
// stands when the old pipeline is gone (I-7d2). Every helper, type and constant they add starts with frz, so that none meets a name of
// another test file of this folder.

// frzDigest is the digest of a set of lines: the first 16 hex digits of the hash of the lines in sorted order, and how many there are.
func frzDigest(lines []string) string {
	sorted := append([]string(nil), lines...)
	sort.Strings(sorted)
	h := kernel.HashBytes([]byte(strings.Join(sorted, "\n")))
	return fmt.Sprintf("%s/%d", h.String()[:16], len(sorted))
}

// frzCount is the number of lines a digest was made of.
func frzCount(digest string) int {
	var n int
	_, _ = fmt.Sscanf(digest[strings.LastIndex(digest, "/")+1:], "%d", &n)
	return n
}
