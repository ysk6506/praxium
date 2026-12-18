package duplicates

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The states of a candidate.
const (
	StateOpen    = "open"
	StateDecided = "decided"
	StateStale   = "stale"
)

// EvidenceSameKeyUnderMergedParents is the reason of a candidate that a merge of parents raised: the two objects are children of the two parents that were merged and have the same
// key under the survivor, so a source that names the parent finds one of them and not the other (ADR-0263). It is no value of an object: the candidate has no hash with it.
const EvidenceSameKeyUnderMergedParents = "same_key_under_merged_parents"

// VerdictDecided is the verdict of a pair a person decided that the scan never found: there is no evidence to show, only the decision.
const VerdictDecided = "none"

// Evidence is one thing that made two objects a candidate: the name of the key or sign that matched, and a hash of the value that matched. The value itself
// is never kept (ADR-0242 decision 2): the hash lets a person see that two candidates matched on the same value, and a reader that may see the value reads it
// from the objects.
type Evidence struct {
	Name      string
	ValueHash string
}

// Candidate is a pair of objects of one type that may be one thing. A and B are in the order of their ids, so a pair has one candidate whatever
// object was seen first. It holds no value of the objects, only the names of the keys and signs that matched and the hashes of their values.
type Candidate struct {
	ID       string
	Type     string
	A, B     graph.ObjectID
	Verdict  string
	Score    float64
	Evidence []Evidence
	// Sources are the sources (ids) of the references of the two objects when the candidate was last seen, sorted.
	Sources  []string
	FirstSeq int64
	LastSeq  int64
	State    string
	// Decision is what a person decided of the pair ("same" or "different"); empty while the pair is open.
	Decision string
	// StaleAt is when an open candidate went stale; zero for any other state. A stale candidate is let go a few days later (PurgeAfter).
	StaleAt time.Time
}

// PurgeAfter is how long a stale candidate is kept before it is let go (ADR-0242 decision 2).
const PurgeAfter = 7 * 24 * time.Hour

// ValueHash is the hash a piece of evidence keeps of a value, with no key: it is tied to the type and the name of the key, so equal values of different keys differ.
// It is what a scan without a key provider keeps; a server keeps KeyedValueHash (ADR-0244).
func ValueHash(typeID, name, value string) string {
	sum := sha256.Sum256([]byte("praxium.duplicate.value.v1\x00" + typeID + "\x00" + name + "\x00" + value))
	return hex.EncodeToString(sum[:12])
}

// KeyedValueHash is ValueHash under the hash key of the installation (ADR-0244, TD-0019): the HMAC of the KG, so a person who reads the hashes of the evidence
// cannot guess a value and check the guess. A value that is hashed under another key is another hash.
func KeyedValueHash(keys graph.KeyProvider, kg graph.KGID, typeID, name, value string) (string, error) {
	h, err := keys.KeyedHash(kg, []byte("praxium.duplicate.value.v2\x00"+typeID+"\x00"+name+"\x00"+value))
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h[:12]), nil
}

// SourceOf is the id of the source of a reference of an object ("<source id>/<dataset>/<key>"); a reference of no source is empty.
func SourceOf(ref string) string {
	if i := strings.IndexByte(ref, '/'); i > 0 {
		return ref[:i]
	}
	return ""
}

// SourcesOf are the sources of the references of an object, sorted and once each.
func SourcesOf(refs ...[]string) []string {
	var out []string
	for _, list := range refs {
		for _, r := range list {
			if s := SourceOf(r); s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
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
	// Source keeps the candidates one of whose objects has a reference of the source; Evidence the ones that matched on the key or sign.
	Source   string
	Evidence string
	// AfterScore, with the id the list is asked to go on after, is the place the page before it ended at, so a page goes on right even when the candidate it ended with is gone
	// (purged or decided) by the time the next one is asked. Nil goes on after the place of the id in the list.
	AfterScore *float64
}

func (f Filter) matches(c Candidate) bool {
	if f.Type != "" && c.Type != f.Type || f.Verdict != "" && c.Verdict != f.Verdict || c.Score < f.MinScore || f.State != "" && c.State != f.State {
		return false
	}
	return f.matchesWhat(c)
}

// matchesWhat is the part of the filter that looks at what the candidate is about: its sources, its evidence and its objects.
func (f Filter) matchesWhat(c Candidate) bool {
	if f.Source != "" && !slices.Contains(c.Sources, f.Source) {
		return false
	}
	if f.Evidence != "" && !slices.ContainsFunc(c.Evidence, func(e Evidence) bool { return e.Name == f.Evidence }) {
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
