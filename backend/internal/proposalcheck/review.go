package proposalcheck

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// What the candidate KG says to the review of a proposal (ADR-0195): the risk grade, the declared intent, the migration of a change that breaks
// compatibility and the saved queries that the change may break.

// The codes of the reasons the candidate adds to a grade.
const (
	CodeObjectsRemoved   = "objects_removed"
	CodeRemovedMany      = "removed_many"
	CodeQueryDefinition  = "query_definition"
	CodeQueryRemoved     = "query_removed"
	CodeEdgeAdded        = "edge_added"
	CodeEdgeChanged      = "edge_changed"
	CodeObjectiveAdded   = "objective_added"
	CodeObjectiveChanged = "objective_changed"
	// RemovedShareForR3 is the share of the objects or the links of the head that, taken away, makes a change R3 (an assumption until measured).
	RemovedShareForR3      = 0.10
	incompleteNeedsPeople  = "the candidate was not computed for every source"
	migrationUnavailable   = "candidate_unavailable"
	migrationIncomplete    = "candidate_incomplete"
	migrationObjectsDelta  = "objects_delta"
	migrationLinksDelta    = "links_delta"
	queryByName            = "name_match"
	maxBrokenQueriesListed = 50
)

// WithCandidate raises the grade of a risk by what the candidate KG shows, and never lowers it (REQ-220): objects or links that the change takes away are at
// least R2, and R3 when a tenth or more of the objects or of the links of the head go. A candidate that was not computed changes nothing; the static grade
// of the change stands.
func WithCandidate(r Risk, c *Candidate) Risk {
	if c == nil || !c.Computed {
		return r
	}
	removedObjects, removedLinks := c.ObjectsRemoved(), c.LinksRemoved()
	if removedObjects == 0 && removedLinks == 0 {
		return r
	}
	grade, code := R2, CodeObjectsRemoved
	msg := fmt.Sprintf("the candidate KG has %d object(s) and %d link(s) fewer than the KG of the head", removedObjects, removedLinks)
	if share(removedObjects, c.ObjectsBase) >= RemovedShareForR3 || share(removedLinks, c.LinksBase) >= RemovedShareForR3 {
		grade, code = R3, CodeRemovedMany
		msg += fmt.Sprintf(": a tenth or more of what the head makes (%d of %d objects, %d of %d links)", removedObjects, c.ObjectsBase, removedLinks, c.LinksBase)
	}
	if c.Sampled {
		msg += " (estimated from a sample of the records)"
	}
	r.Reasons = append(r.Reasons, Reason{Kind: "candidate", Op: "compute", Code: code, Grade: grade, Message: msg})
	r.Grade = higher(r.Grade, grade)
	r.KGEffect = true
	r.Need = NeedOf(r.Grade)
	return r
}

func share(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}
	return float64(part) / float64(whole)
}

// breakingCodes are the codes of the reasons that break compatibility: what reads the KG by a property, an identity key or a feed stops working or finds other
// objects (REQ-109).
var breakingCodes = map[string]bool{CodeIdentityRule: true, CodePropertyGone: true, CodeFeedRemoved: true}

// MigrationCheck says whether a change breaks compatibility, whether the author wrote the migration and whether the dry run on the stored records confirms it.
type MigrationCheck struct {
	// Required is true when a reason of the grade breaks compatibility; Breaking says which.
	Required bool     `json:"required"`
	Breaking []string `json:"breaking"`
	Declared bool     `json:"declared"`
	// Verified is true when the migration is written and the candidate KG was computed for every source and shows what the author declared of the change in the
	// numbers of objects and links. Reasons say why not.
	Verified    bool         `json:"verified"`
	Differences []Difference `json:"differences"`
}

// CheckMigration judges the migration of a proposal against its risk and its candidate. It asks for the migration only of a change that breaks compatibility.
func CheckMigration(r Risk, rat *definitions.Rationale, c *Candidate) MigrationCheck {
	out := MigrationCheck{Breaking: []string{}, Differences: []Difference{}}
	for _, rs := range r.Reasons {
		if breakingCodes[rs.Code] {
			out.Breaking = append(out.Breaking, rs.Message)
		}
	}
	out.Required = len(out.Breaking) > 0
	out.Declared = rat != nil && rat.Migration != nil && strings.TrimSpace(rat.Migration.Summary) != ""
	if !out.Required || !out.Declared {
		return out
	}
	diff := func(field, declared, observed, msg string) {
		out.Differences = append(out.Differences, Difference{Field: field, Declared: declared, Observed: observed, Message: msg})
	}
	switch {
	case c == nil || !c.Computed:
		diff(migrationUnavailable, "", "", "the candidate KG was not computed, so the migration is written and not confirmed")
	case len(c.Incomplete) > 0:
		diff(migrationIncomplete, "", "", incompleteNeedsPeople+": the records of "+incompleteSources(c)+" are not there to compute from")
	default:
		for _, d := range deltaDiffs(rat.Intent, c) {
			out.Differences = append(out.Differences, d)
		}
	}
	out.Verified = len(out.Differences) == 0
	return out
}

func incompleteSources(c *Candidate) string {
	var names []string
	for _, i := range c.Incomplete {
		names = append(names, i.Source+" ("+i.Reason+")")
	}
	return strings.Join(names, ", ")
}

// deltaDiffs sets the declared net changes of the numbers of objects and links against what the candidate shows.
func deltaDiffs(in *definitions.Intent, c *Candidate) []Difference {
	if in == nil || c == nil || !c.Computed || len(c.Incomplete) > 0 {
		return nil // a source that was not computed leaves the numbers out, so they are not set against what was declared
	}
	var out []Difference
	check := func(field string, declared *int, observed int64, what string) {
		if declared == nil {
			return
		}
		if !within(int64(*declared), observed, c.Sampled) {
			msg := fmt.Sprintf("declared that %s change by %d and the candidate KG shows %d", what, *declared, observed)
			if c.Sampled {
				msg += " (estimated from a sample)"
			}
			out = append(out, Difference{Field: field, Declared: fmt.Sprint(*declared), Observed: fmt.Sprint(observed), Message: msg})
		}
	}
	check(migrationObjectsDelta, in.ObjectsDelta, c.ObjectsNext-c.ObjectsBase, "the objects")
	check(migrationLinksDelta, in.LinksDelta, c.LinksNext-c.LinksBase, "the links")
	return out
}

// within says that a declared number is the observed one, or near it when the observed one is an estimate from a sample (a tenth of the larger).
func within(declared, observed int64, sampled bool) bool {
	if declared == observed {
		return true
	}
	if !sampled {
		return false
	}
	d := declared - observed
	if d < 0 {
		d = -d
	}
	big := max(abs64(declared), abs64(observed))
	return float64(d) <= float64(big)*0.1
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// QueryRef is a saved query of the head, as the check of what a change breaks reads it: its id and its text.
type QueryRef struct {
	ID  string
	SQL string
}

// BrokenQuery is a saved query that the change may break: it names what the change takes away. Certainty says how it was found.
type BrokenQuery struct {
	ID        string   `json:"id"`
	Names     []string `json:"names"`
	Certainty string   `json:"certainty"`
}

// BrokenQueries finds the saved queries of the head that name a property the entries take away or an edge definition they remove, by the words of the text of
// the query (REQ-594). It is a reading of the text and not a preparation by the database: a word that is the name of a property the change removes may be
// something else in the query, so it says may break, and the check that prepares every saved query again after the merge (ADR-0186) is what says it does.
func BrokenQueries(entries []definitions.BranchEntry, base func(string) (definitions.ResolvedItem, bool), queries []QueryRef, edgeView func(id string) string) []BrokenQuery {
	gone := goneNames(entries, base, edgeView)
	if len(gone) == 0 || len(queries) == 0 {
		return []BrokenQuery{}
	}
	out := []BrokenQuery{}
	for _, q := range queries {
		words := wordsOf(q.SQL)
		var hit []string
		for name := range gone {
			if words[strings.ToLower(name)] {
				hit = append(hit, name)
			}
		}
		if len(hit) == 0 {
			continue
		}
		sortStrings(hit)
		out = append(out, BrokenQuery{ID: q.ID, Names: hit, Certainty: queryByName})
		if len(out) >= maxBrokenQueriesListed {
			break
		}
	}
	return out
}

// goneNames are the names that the entries take away from what a saved query can read: the properties of an overlay that are removed or have another name, and
// the view of an edge definition that is removed.
func goneNames(entries []definitions.BranchEntry, base func(string) (definitions.ResolvedItem, bool), edgeView func(string) string) map[string]bool {
	gone := map[string]bool{}
	for _, e := range entries {
		switch e.Kind {
		case model.OverlayKind:
			goneOfOverlay(e, base, gone)
		case definitions.KindEdgeDefinition:
			if e.Op == definitions.OpRemove && edgeView != nil {
				if name := edgeView(strings.TrimPrefix(e.ItemID, definitions.EdgeItemPrefix)); name != "" {
					gone[name] = true
				}
			}
		}
	}
	return gone
}

// goneOfOverlay adds to gone the property names that an overlay entry removes or renames.
func goneOfOverlay(e definitions.BranchEntry, base func(string) (definitions.ResolvedItem, bool), gone map[string]bool) {
	old, ok := base(e.ItemID)
	if !ok || e.Op == definitions.OpAdd {
		return
	}
	before, err := model.ParseOverlay(old.Body)
	if err != nil {
		return
	}
	now := map[model.PropertyID]string{}
	if e.Op != definitions.OpRemove {
		if after, err := model.ParseOverlay(e.Body); err == nil {
			for _, p := range after.Properties {
				now[p.ID] = p.Name
			}
		}
	}
	for _, p := range before.Properties {
		if name, kept := now[p.ID]; !kept || name != p.Name {
			gone[p.Name] = true
		}
	}
}

// wordsOf are the words of a text, in lower case: runs of letters, digits and underscores. A quoted name is its words.
func wordsOf(text string) map[string]bool {
	out := map[string]bool{}
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			out[b.String()] = true
			b.Reset()
		}
	}
	for _, r := range strings.ToLower(text) {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
			b.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return out
}

func sortStrings(s []string) { sort.Strings(s) }
