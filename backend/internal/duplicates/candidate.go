package duplicates

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The states of a candidate.
const (
	StateOpen    = "open"
	StateDecided = "decided"
	StateStale   = "stale"
)

// Candidate is a pair of objects of one type that may be one thing. A and B are in the order of their ids, so a pair has one candidate whatever
// object was seen first. It holds no value of the objects, only the names of the keys and signs that matched.
type Candidate struct {
	ID       string
	Type     string
	A, B     graph.ObjectID
	Verdict  string
	Score    float64
	Evidence []string
	FirstSeq int64
	LastSeq  int64
	State    string
	// Decision is what a person decided of the pair ("same" or "different"); empty while the pair is open.
	Decision string
}

// CandidateID is the id of the candidate of a pair of objects; it does not depend on the order of the two.
func CandidateID(typeID string, a, b graph.ObjectID) string {
	x, y := a.String(), b.String()
	if y < x {
		x, y = y, x
	}
	sum := sha256.Sum256([]byte("praxium.duplicate.v1\x00" + typeID + "\x00" + x + "\x00" + y))
	return "dc-" + hex.EncodeToString(sum[:12])
}

// Pair orders two ids.
func Pair(a, b graph.ObjectID) (graph.ObjectID, graph.ObjectID) {
	if b.String() < a.String() {
		return b, a
	}
	return a, b
}

// Filter says which candidates a list wants.
type Filter struct {
	Type     string
	Verdict  string
	MinScore float64
	State    string
	Object   graph.ObjectID
}

func (f Filter) matches(c Candidate) bool {
	if f.Type != "" && c.Type != f.Type {
		return false
	}
	if f.Verdict != "" && c.Verdict != f.Verdict {
		return false
	}
	if c.Score < f.MinScore {
		return false
	}
	if f.State != "" && c.State != f.State {
		return false
	}
	return f.Object.IsZero() || c.A == f.Object || c.B == f.Object
}

func sortCandidates(cs []Candidate) {
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].Score != cs[j].Score {
			return cs[i].Score > cs[j].Score
		}
		return cs[i].ID < cs[j].ID
	})
}
