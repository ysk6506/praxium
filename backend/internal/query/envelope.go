package query

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// Answer is one answer: the envelope (the "meta" of the HTTP answer) and the body.
type Answer[T any] struct {
	Meta Envelope `json:"meta"`
	Data T        `json:"data"`
}

// Envelope is the part of an answer every query shares (kg-queries.md 4).
// health_hint, model_limits and served_by's built_at are not filled yet: no
// health data and no projection exist.
type Envelope struct {
	AsOf           AsOf           `json:"as_of"`
	VolatileAsOf   string         `json:"volatile_as_of"`
	ServedBy       ServedBy       `json:"served_by"`
	Freshness      Freshness      `json:"freshness"`
	Evidence       Evidence       `json:"evidence"`
	ResultComplete ResultComplete `json:"result_complete"`
	Hidden         *Hidden        `json:"hidden,omitempty"`
	ModelLimits    []string       `json:"model_limits"`
	Warnings       []string       `json:"warnings"`
}

// AsOf says up to which point the answer reflects the KG.
type AsOf struct {
	KGID string `json:"kg_id"`
	// KGAlias is the alias the KG answers to ("main" for the production KG), or nil for a KG that has none (ADR-0253: a KG is told by its id and its alias).
	KGAlias       *string `json:"kg_alias"`
	Generation    int     `json:"generation"`
	ChangeSeq     int64   `json:"change_seq"`
	SealedVersion *string `json:"sealed_version"`
	// Pinned says the read was held to a version or a change number of the caller, not to the head of the KG (REQ-129). Then the answer is as of that
	// point, and asking again gives the same answer.
	Pinned bool `json:"pinned,omitempty"`
}

// ServedBy names the role that answered; the reference implementation is `api_sql`.
type ServedBy struct {
	Role string `json:"role"`
}

// Freshness is the worst source among the values the answer used.
//
// State is stale when a value the answer used is older than the period its property expects, fresh when every value that has a period is
// within it, and no_expected_period when none has one (ADR-0199 decision 3). StaleCount counts the stale values used.
type Freshness struct {
	WorstSourceID    *string `json:"worst_source_id"`
	OldestAgeSeconds *int64  `json:"oldest_age_seconds"`
	State            string  `json:"state"`
	StaleCount       int     `json:"stale_count,omitempty"`
}

// Freshness states of a value and of an answer. FreshnessUnknown is a value whose property expects a period and whose observation time
// is not known: it can be neither fresh nor stale.
const (
	FreshnessFresh    = "fresh"
	FreshnessStale    = "stale"
	FreshnessNoPeriod = "no_expected_period"
	FreshnessUnknown  = "unknown"
)

// Evidence is what the answer stands on: the lowest grade used, the counts per
// grade, the kinds of basis and the age of the oldest observation.
type Evidence struct {
	MinGrade              *model.Grade `json:"min_grade"`
	Counts                GradeCounts  `json:"counts"`
	Kinds                 []string     `json:"kinds"`
	ObservationAgeSeconds *int64       `json:"observation_age_seconds"`
}

// GradeCounts counts used inputs per grade.
type GradeCounts struct {
	Fact    int `json:"fact"`
	Assumed int `json:"assumed"`
	Unknown int `json:"unknown"`
}

// DefaultTotalCap is how many matches a list counts exactly (the server setting total_cap, ADR-0241): a list that matches more says the cap and
// total_relation "gte", the way a search engine says "10,000+".
const DefaultTotalCap = 10000

// The two things total_relation says about total.
const (
	TotalEqual   = "eq"
	TotalAtLeast = "gte"
)

// CapTotal cuts a count at the cap: a count above the cap is the cap and "gte". A cap of zero or less is DefaultTotalCap.
func CapTotal(total, limit int) (int, string) {
	if limit <= 0 {
		limit = DefaultTotalCap
	}
	if total > limit {
		return limit, TotalAtLeast
	}
	return total, TotalEqual
}

// ResultComplete says whether the answer holds everything the query matched.
type ResultComplete struct {
	Total int `json:"total"`
	// TotalRelation is "gte" when Total is only the cap and more match; empty is "eq".
	TotalRelation string  `json:"-"`
	Returned      int     `json:"returned"`
	Truncated     bool    `json:"truncated"`
	Reason        *string `json:"reason"`
	NextCursor    *string `json:"next_cursor"`
}

// MarshalJSON writes the result_complete with total_relation (ADR-0241) and has_more, the one flag every list answers with whether another page follows (ADR-0223): it is true when a
// cursor of the next page is given, so that no read can say one thing and the other.
func (r ResultComplete) MarshalJSON() ([]byte, error) {
	type plain ResultComplete
	relation := r.TotalRelation
	if relation == "" {
		relation = TotalEqual
	}
	return json.Marshal(struct {
		plain
		TotalRelation string `json:"total_relation"`
		HasMore       bool   `json:"has_more"`
	}{plain(r), relation, r.NextCursor != nil})
}

// Hidden is what the read filter took out of the answer. A caller whose scope
// is not the whole gets presence only (the counts are null).
type Hidden struct {
	PassedCount  *int `json:"hidden_passed_count"`
	ReachedCount *int `json:"hidden_reached_count"`
	Passed       bool `json:"hidden_passed"`
	Reached      bool `json:"hidden_reached"`
}

// Usage collects the inputs an answer used, to fill evidence and freshness.
type Usage struct {
	counts   GradeCounts
	grades   []model.Grade
	kinds    map[model.Basis]bool
	oldest   time.Time
	oldestID string
	oldObs   time.Time
	now      time.Time
	fresh    map[string]int
}

func NewUsage(now time.Time) *Usage {
	return &Usage{kinds: map[model.Basis]bool{}, now: now, fresh: map[string]int{}}
}

// add records one value or link: its grade, basis, when the source saw it and which source.
func (u *Usage) Add(g model.Grade, b model.Basis, seen, source string) {
	switch g {
	case model.GradeFact:
		u.counts.Fact++
	case model.GradeAssumed:
		u.counts.Assumed++
	default:
		u.counts.Unknown++
	}
	u.grades = append(u.grades, g)
	if b != "" {
		u.kinds[b] = true
	}
	t, err := time.Parse(time.RFC3339, seen)
	if err != nil {
		return
	}
	if u.oldest.IsZero() || t.Before(u.oldest) {
		u.oldest, u.oldestID = t, source
	}
	if b == model.BasisObserved && (u.oldObs.IsZero() || t.Before(u.oldObs)) {
		u.oldObs = t
	}
}

func (u *Usage) age(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	s := int64(u.now.Sub(t) / time.Second)
	if s < 0 {
		s = 0
	}
	return &s
}

// addFresh records the freshness state of one value used.
func (u *Usage) addFresh(state string) { u.fresh[state]++ }

// AddFresh records the freshness state of one value used.
func (u *Usage) AddFresh(state string) { u.addFresh(state) }

func (u *Usage) Freshness() Freshness {
	f := Freshness{State: FreshnessNoPeriod, OldestAgeSeconds: u.age(u.oldest), StaleCount: u.fresh[FreshnessStale]}
	switch {
	case u.fresh[FreshnessStale] > 0:
		f.State = FreshnessStale
	case u.fresh[FreshnessFresh] > 0 && u.fresh[FreshnessUnknown] == 0:
		f.State = FreshnessFresh
	case u.fresh[FreshnessUnknown] > 0:
		f.State = FreshnessUnknown
	}
	if !u.oldest.IsZero() && u.oldestID != "" {
		id := u.oldestID
		f.WorstSourceID = &id
	}
	return f
}

func (u *Usage) Evidence() Evidence {
	e := Evidence{Counts: u.counts, Kinds: []string{}, ObservationAgeSeconds: u.age(u.oldObs)}
	if len(u.grades) > 0 {
		low := model.Lowest(u.grades...)
		e.MinGrade = &low
	}
	for k := range u.kinds {
		e.Kinds = append(e.Kinds, string(k))
	}
	sort.Strings(e.Kinds)
	return e
}

// hiddenCounts counts the objects the read filter removed.
type hiddenCounts struct {
	passed  map[string]bool
	reached map[string]bool
}

func newHidden() *hiddenCounts {
	return &hiddenCounts{passed: map[string]bool{}, reached: map[string]bool{}}
}

func (h *hiddenCounts) result(exact bool) *Hidden {
	out := Hidden{Passed: len(h.passed) > 0, Reached: len(h.reached) > 0}
	if exact {
		p, r := len(h.passed), len(h.reached)
		out.PassedCount, out.ReachedCount = &p, &r
	}
	return &out
}
