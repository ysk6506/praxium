package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"sort"
	"strings"
)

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
