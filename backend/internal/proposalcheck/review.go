package proposalcheck

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// What the candidate KG says to the review of a proposal (ADR-0195): the risk grade, the declared intent, the migration of a change that breaks
// compatibility and the saved queries that the change may break.

// The codes of the reasons the candidate adds to a grade.
const (
	CodeObjectsRemoved    = "objects_removed"
	CodeRemovedMany       = "removed_many"
	CodeValuesChanged     = "values_changed"
	CodeValuesChangedMany = "values_changed_many"
	CodeQueryDefinition   = "query_definition"
	CodeQueryRemoved      = "query_removed"
	CodeEdgeAdded         = "edge_added"
	CodeEdgeChanged       = "edge_changed"
	CodeObjectiveAdded    = "objective_added"
	CodeObjectiveChanged  = "objective_changed"
	CodeAlertRuleAdded    = "alert_rule_added"
	CodeAlertRuleChanged  = "alert_rule_changed"
	CodeAlertRuleOff      = "alert_rule_off"
	// RemovedShareForR3 is the share of the objects or the links of the head that, taken away, makes a change R3 (an assumption until measured).
	RemovedShareForR3 = 0.10
	// ModifiedShareForR3 is the share of the objects of the head whose attribute values change that makes a change R3 (an assumption until measured).
	ModifiedShareForR3     = 0.10
	incompleteNeedsPeople  = "the candidate was not computed for every source"
	migrationUnavailable   = "candidate_unavailable"
	migrationIncomplete    = "candidate_incomplete"
	migrationObjectsDelta  = "objects_delta"
	migrationLinksDelta    = "links_delta"
	queryByName            = "name_match"
	maxBrokenQueriesListed = 50
)

// WithCandidate raises the grade of a risk by what the candidate KG shows, and never lowers it (REQ-220, ADR-0208): objects or links that the change takes away are
// at least R2, and R3 when a tenth or more of the objects or of the links of the head go; objects whose attribute values change are at least R2 as well, and R3 when
// a tenth or more of the objects of the head change their values. A candidate that was not computed changes nothing; the static grade of the change stands. The
// grade is not lowered because the candidate is a computation from the records the KG keeps, which lacks what the sources hold now, the merge with the KG and
// the ranking of the feeds: a change that looks small there is not for that reason a small change, so a lower grade is the work of the policy that grades the
// kinds of change, which has to be approved, and not of a dry run.
func WithCandidate(r Risk, c *Candidate) Risk {
	if c == nil || !c.Computed {
		return r
	}
	r = withValues(r, c)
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

// withValues adds the reason of the objects whose attribute values change.
func withValues(r Risk, c *Candidate) Risk {
	modified := c.ObjectsModified()
	if modified == 0 {
		return r
	}
	grade, code := R2, CodeValuesChanged
	msg := fmt.Sprintf("the candidate KG gives other attribute values to %d object(s) of %d that the KG of the head makes", modified, c.ObjectsBase)
	if share(modified, c.ObjectsBase) >= ModifiedShareForR3 {
		grade, code = R3, CodeValuesChangedMany
		msg += ": a tenth or more of them"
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

// BrokenInput is what the check of the saved queries reads (REQ-594, ADR-0208).
type BrokenInput struct {
	Entries []definitions.BranchEntry
	// Base finds an item of the head by its id.
	Base func(string) (definitions.ResolvedItem, bool)
	// Queries are the saved queries of the head.
	Queries []QueryRef
	// EdgeView is the name of the view of an edge definition, by its id.
	EdgeView func(id string) string
	// Mappings are the mapping items of the head, and TypeView is the name of the view of an object type: with both, an object type that no feed makes any more is a
	// name that goes. Without them the removal of a type is not looked for.
	Mappings []definitions.ResolvedItem
	TypeView func(typeName string) string
}

// BrokenQueries finds the saved queries of the head that name a property the entries take away or an edge definition they remove, by the words of the text of
// the query (REQ-594). It is a reading of the text and not a preparation by the database: a word that is the name of a property the change removes may be
// something else in the query, so it says may break, and the check that prepares every saved query again after the merge (ADR-0186) is what says it does.
func BrokenQueries(entries []definitions.BranchEntry, base func(string) (definitions.ResolvedItem, bool), queries []QueryRef, edgeView func(id string) string) []BrokenQuery {
	return BrokenQueriesOf(BrokenInput{Entries: entries, Base: base, Queries: queries, EdgeView: edgeView})
}

// BrokenQueriesOf is BrokenQueries with the removal of an object type looked for too, and a changed edge definition: a query that reads the view of an edge
// definition whose text changes may return other rows, and one that reads the view of a type no feed makes any more reads a view that is not there (ADR-0208).
func BrokenQueriesOf(in BrokenInput) []BrokenQuery {
	gone := goneNames(in)
	if len(gone) == 0 || len(in.Queries) == 0 {
		return []BrokenQuery{}
	}
	out := []BrokenQuery{}
	for _, q := range in.Queries {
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

// goneNames are the names that the entries take away from what a saved query can read or change under it: the properties of an overlay that are removed or have
// another name, the view of an edge definition that is removed or changed, and the view of an object type that no feed makes any more.
func goneNames(in BrokenInput) map[string]bool {
	gone := map[string]bool{}
	for _, e := range in.Entries {
		if e.Kind == "" && in.Base != nil { // a removal of an older branch holds no kind; the item of the head says it
			if it, ok := in.Base(e.ItemID); ok {
				e.Kind = it.Kind
			}
		}
		switch e.Kind {
		case model.OverlayKind:
			goneOfOverlay(e, in.Base, gone)
		case definitions.KindEdgeDefinition:
			if (e.Op == definitions.OpRemove || e.Op == definitions.OpModify) && in.EdgeView != nil {
				if name := in.EdgeView(strings.TrimPrefix(e.ItemID, definitions.EdgeItemPrefix)); name != "" {
					gone[name] = true
				}
			}
		}
	}
	goneTypes(in, gone)
	return gone
}

// goneTypes adds the views of the object types that the mappings of the head make and the mappings after the entries do not.
func goneTypes(in BrokenInput, gone map[string]bool) {
	if in.TypeView == nil || len(in.Mappings) == 0 {
		return
	}
	after, touched := mappingsAfter(in)
	if !touched {
		return
	}
	now := map[string]bool{}
	for _, body := range after {
		for t := range typesOfMapping(body) {
			now[t] = true
		}
	}
	for _, it := range in.Mappings {
		for t := range typesOfMapping(it.Body) {
			if !now[t] {
				gone[in.TypeView(t)] = true
			}
		}
	}
}

// mappingsAfter are the mapping documents of the head with the entries applied, by item id, and whether an entry touched a mapping at all.
func mappingsAfter(in BrokenInput) (after map[string][]byte, touched bool) {
	after = map[string][]byte{}
	for _, it := range in.Mappings {
		after[it.ItemID] = it.Body
	}
	for _, e := range in.Entries {
		if _, isMapping := after[e.ItemID]; !isMapping && e.Kind != ingest.ItemKindMapping {
			continue
		}
		touched = true
		if e.Op == definitions.OpRemove {
			delete(after, e.ItemID)
		} else {
			after[e.ItemID] = e.Body
		}
	}
	return after, touched
}

// typesOfMapping are the object types the feeds of a mapping document name.
func typesOfMapping(body []byte) map[string]bool {
	out := map[string]bool{}
	m, err := ingest.ParseMapping(bytes.NewReader(body))
	if err != nil {
		return out
	}
	for _, f := range m.Feeds {
		if f.ObjectType != "" {
			out[f.ObjectType] = true
		}
	}
	return out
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
