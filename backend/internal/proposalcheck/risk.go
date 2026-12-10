package proposalcheck

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Grade is the risk of a proposal: R0 changes no result in the KG, R1 a little, R2 the mapping and the feeds, R3 what can
// break or loosen something. R3 is always seen by a person.
type Grade string

// The grades.
const (
	R0 Grade = "R0"
	R1 Grade = "R1"
	R2 Grade = "R2"
	R3 Grade = "R3"
)

// Rank is the order of a grade: 0 for R0 to 3 for R3. A grade that is none of them ranks as R3.
func (g Grade) Rank() int {
	switch g {
	case R0:
		return 0
	case R1:
		return 1
	case R2:
		return 2
	}
	return 3
}

func higher(a, b Grade) Grade {
	if a == "" || b.Rank() > a.Rank() {
		return b
	}
	return a
}

// The codes of the reasons of a grade.
const (
	CodeDisplayOnly     = "display_only"
	CodeTestsOnly       = "tests_only"
	CodeSourceSwitch    = "source_switch"
	CodeSourceDatasets  = "source_datasets"
	CodeConnection      = "connection"
	CodeMappingChange   = "mapping_change"
	CodeIdentityRule    = "identity_rule"
	CodeFeedRemoved     = "feed_removed"
	CodeItemRemoved     = "item_removed"
	CodeOverlayChange   = "overlay_change"
	CodeSensitivityDown = "sensitivity_lowered"
	CodeSensitivityUp   = "sensitivity_raised"
	CodeScopeKeyOn      = "scope_key_on"
	CodeScopeKeyOff     = "scope_key_off"
	CodePropertyGone    = "property_removed"
	CodeKindUnknown     = "kind_unclassified"
	CodeUnreadable      = "unreadable_body"
	CodeWideReach       = "wide_reach"
)

// Reason says why one item gives the grade it gives: a floor of its kind, or the change itself.
type Reason struct {
	ItemID  string `json:"item_id"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Op      string `json:"op"`
	Code    string `json:"code"`
	Grade   Grade  `json:"grade"`
	Message string `json:"message"`
	// Floor is true for a reason that holds whatever the KG says: the item is of a kind that is risky in itself.
	Floor bool `json:"floor,omitempty"`
}

// Reach is what a change of one item reaches among the definitions, as the lineage computes it from the head: the object types and
// link types and the definition items that depend on it.
type Reach struct {
	Types      []string
	Dependents []string
	// Queries are the saved queries and the edge definitions that read what the change reaches. They are told with the reason but never counted towards the
	// wide reach, which counts the types, mappings and sources only: a type read by many queries would else be R3 for that alone (ADR-0208).
	Queries []string
}

// Limits are the sizes of a reach above which a change is R3. The values are assumptions until they are measured (defaults.md).
type Limits struct {
	// WideTypes is the most object types and link types a change may reach and stay below R3.
	WideTypes int
	// WideDependents is the most dependent items.
	WideDependents int
}

// DefaultLimits are the limits a zero Limits takes.
var DefaultLimits = Limits{WideTypes: 5, WideDependents: 10}

// Input is what the grade is computed from.
type Input struct {
	Entries []definitions.BranchEntry
	// Base gives the item of the main line the entry is made on, for the old content of a modification or a removal.
	Base func(itemID string) (definitions.ResolvedItem, bool)
	// Reach gives what a change of the item reaches; nil reaches nothing.
	Reach  func(itemID string) Reach
	Limits Limits
}

// Risk is the grade of a proposal with what it rests on and what it asks of the approvals.
type Risk struct {
	Grade   Grade    `json:"grade"`
	Reasons []Reason `json:"reasons"`
	// Floor is the highest grade a floor of a kind gives; empty when no floor holds.
	Floor Grade `json:"floor,omitempty"`
	// KGEffect is false when no change of the proposal can change a result in the KG.
	KGEffect bool `json:"kg_effect"`
	// Types are the object types and link types the change makes or reaches.
	Types []string `json:"types"`
	Need  definitions.ApprovalNeed
}

// NeedOf is what a grade asks of the approvals: one approval of anyone who may approve, and for R3 two people, one of them an admin.
func NeedOf(g Grade) definitions.ApprovalNeed {
	if g == R3 {
		return definitions.ApprovalNeed{Count: 2, Roles: []string{"admin"}}
	}
	return definitions.ApprovalNeed{Count: 1}
}

// Assess computes the grade of the entries of a branch: for each entry the grade of its change, and over them the highest. The
// grade does not depend on who wrote the proposal.
func Assess(in Input) Risk {
	lim := in.Limits.withDefaults()
	r := Risk{Grade: R0}
	types := map[string]bool{}
	for _, e := range in.Entries {
		e = named(in, e)
		c, reach := assessEntry(in, e, lim)
		for _, t := range append(slices.Clone(reach.Types), writtenTypes(e)...) {
			types[t] = true
		}
		r.Reasons = append(r.Reasons, Reason{ItemID: e.ItemID, Kind: e.Kind, Name: e.Name, Op: string(e.Op), Code: c.code, Grade: c.grade, Message: c.msg, Floor: c.floor})
		r.Grade = higher(r.Grade, c.grade)
		if c.floor {
			r.Floor = higher(r.Floor, c.grade)
		}
		r.KGEffect = r.KGEffect || c.effect
	}
	for t := range types {
		r.Types = append(r.Types, t)
	}
	sort.Strings(r.Types)
	r.Need = NeedOf(r.Grade)
	return r
}

// named gives an entry that removes an item the kind and the name of the item it removes: a branch keeps a removal as the ID of the item alone, and a grade
// that goes by the kind (a saved query that is removed is R2, a kind that is not known is R3) would not know what it grades (ADR-0208).
func named(in Input, e definitions.BranchEntry) definitions.BranchEntry {
	if e.Kind != "" || in.Base == nil {
		return e
	}
	if it, ok := in.Base(e.ItemID); ok {
		e.Kind, e.Name = it.Kind, it.Name
	}
	return e
}

func (l Limits) withDefaults() Limits {
	if l.WideTypes <= 0 {
		l.WideTypes = DefaultLimits.WideTypes
	}
	if l.WideDependents <= 0 {
		l.WideDependents = DefaultLimits.WideDependents
	}
	return l
}

// assessEntry grades one entry, with what a change of its item reaches; a reach above the limits makes it R3.
func assessEntry(in Input, e definitions.BranchEntry, lim Limits) (verdict, Reach) {
	var old *definitions.ResolvedItem
	if in.Base != nil {
		if it, ok := in.Base(e.ItemID); ok {
			old = &it
		}
	}
	c := classify(e, old)
	reach := Reach{}
	if in.Reach != nil && e.Op != definitions.OpAdd {
		reach = in.Reach(e.ItemID)
	}
	if c.effect && (len(reach.Types) > lim.WideTypes || len(reach.Dependents) > lim.WideDependents) {
		c = verdict{grade: R3, code: CodeWideReach, effect: true,
			msg: wideMessage(reach, lim)}
	}
	return c, reach
}

// verdict is the grade of one entry.
type verdict struct {
	grade  Grade
	code   string
	msg    string
	floor  bool
	effect bool
}

func classify(e definitions.BranchEntry, old *definitions.ResolvedItem) verdict {
	switch e.Kind {
	case ingest.ItemKindSource:
		return classifySource(e, old)
	case ingest.ItemKindMapping:
		return classifyMapping(e, old)
	case model.OverlayKind:
		return classifyOverlay(e, old)
	case definitions.KindSavedQuery:
		return classifyQuery(e)
	case definitions.KindEdgeDefinition:
		return classifyEdge(e)
	case definitions.KindObjective:
		return classifyObjective(e)
	case definitions.KindAlertRule:
		return classifyAlertRule(e)
	}
	return verdict{R3, CodeKindUnknown, fmt.Sprintf("the items of the kind %q have no grade of their own yet, so a person looks at them", e.Kind), true, true}
}

func unreadable(e definitions.BranchEntry, err error) verdict {
	return verdict{R3, CodeUnreadable, "the body cannot be read as its kind to tell how risky the change is: " + err.Error(), true, true}
}

func classifySource(e definitions.BranchEntry, old *definitions.ResolvedItem) verdict {
	if e.Op == definitions.OpRemove {
		return verdict{R3, CodeItemRemoved, "a source is removed; what reads it stops", false, true}
	}
	after, err := ingest.ParseAdapterSource(bytes.NewReader(e.Body))
	if err != nil {
		return unreadable(e, err)
	}
	if e.Op == definitions.OpAdd || old == nil {
		if after.Connection != nil || len(after.Webhooks) > 0 {
			return verdict{R3, CodeConnection, "a new source says where it is reached (its connection or webhooks)", true, true}
		}
		return verdict{R2, CodeSourceDatasets, "a new source with datasets", false, true}
	}
	before, err := ingest.ParseAdapterSource(bytes.NewReader(old.Body))
	if err != nil {
		return unreadable(e, err)
	}
	if ch := ingest.ClassifyChange(before, after); ch.Kind == ingest.ChangeConnection {
		return verdict{R3, CodeConnection, fmt.Sprintf("the change touches where the source is reached or how (%v)", ch.Reasons), true, true}
	}
	if sameWithout(before, after, func(s *ingest.Source) { s.Name, s.Windows = "", nil }) {
		return verdict{R0, CodeDisplayOnly, "only the name or the times of day of the source change; no result in the KG changes", false, false}
	}
	if sameWithout(before, after, func(s *ingest.Source) { s.Name, s.Windows, s.Disabled, s.Rank = "", nil, false, 0 }) {
		// R2 and not R1 (ADR-0217): the rank decides which source's value wins and which ends a record when several sources feed one mapping (ADR-0150, ADR-0160),
		// and a source switched off stops feeding what it made (its objects are closed once they are unseen for long enough) and stops a mapping that reads it by
		// name (ADR-0205), while one switched on starts to bring records into the KG. Each changes results in the KG, so a person looks, and the first run of what
		// it reaches waits for the review.
		return verdict{R2, CodeSourceSwitch, "the source is switched on or off or ranked differently; the datasets are the same, but what feeds the KG and which source's value wins change", false, true}
	}
	return verdict{R2, CodeSourceDatasets, "the datasets or limits of the source change", false, true}
}

func sameWithout(a, b ingest.Source, clear func(*ingest.Source)) bool {
	clear(&a)
	clear(&b)
	return reflect.DeepEqual(a, b)
}

func classifyMapping(e definitions.BranchEntry, old *definitions.ResolvedItem) verdict {
	if e.Op == definitions.OpRemove {
		return verdict{R3, CodeItemRemoved, "a mapping is removed; the objects and links it makes are no longer fed", false, true}
	}
	after, err := ingest.ParseMapping(bytes.NewReader(e.Body))
	if err != nil {
		return unreadable(e, err)
	}
	if e.Op == definitions.OpAdd || old == nil {
		return verdict{R2, CodeMappingChange, "a new mapping makes objects and links", false, true}
	}
	before, err := ingest.ParseMapping(bytes.NewReader(old.Body))
	if err != nil {
		return unreadable(e, err)
	}
	b2, a2 := before, after
	b2.Tests, a2.Tests = nil, nil
	if reflect.DeepEqual(b2, a2) {
		return verdict{R0, CodeTestsOnly, "only the sample tests of the mapping change; no result in the KG changes", false, false}
	}
	if v, risky := feedFloor(before, after); risky {
		return v
	}
	return verdict{R2, CodeMappingChange, "the feeds, refinements or links of the mapping change", false, true}
}

func classifyOverlay(e definitions.BranchEntry, old *definitions.ResolvedItem) verdict {
	if e.Op == definitions.OpRemove {
		return verdict{R3, CodeItemRemoved, "the organization properties of a type are removed", false, true}
	}
	after, err := model.ParseOverlay(e.Body)
	if err != nil {
		return unreadable(e, err)
	}
	if e.Op == definitions.OpAdd || old == nil {
		if name := firstScopeKey(after); name != "" {
			return scopeKeyOn(name)
		}
		return verdict{R1, CodeOverlayChange, "organization properties are added", false, true}
	}
	before, err := model.ParseOverlay(old.Body)
	if err != nil {
		return unreadable(e, err)
	}
	if v, done := propertyVerdict(before, after); done {
		return v
	}
	return verdict{R1, CodeOverlayChange, "organization properties change; none is removed or opened up", false, true}
}

func sensitivityRank(s model.Sensitivity) int {
	switch s {
	case model.SensitivityConfidential:
		return 2
	case model.SensitivityRestricted:
		return 1
	}
	return 0
}

// writtenTypes are the object types and link types a mapping entry makes, from its body.
func writtenTypes(e definitions.BranchEntry) []string {
	if e.Kind != ingest.ItemKindMapping || e.Op == definitions.OpRemove {
		return nil
	}
	m, err := ingest.ParseMapping(bytes.NewReader(e.Body))
	if err != nil {
		return nil
	}
	var out []string
	for _, f := range m.Feeds {
		out = append(out, f.ObjectType)
	}
	for _, l := range m.Links {
		out = append(out, l.LinkType)
	}
	return out
}

// feedFloor finds the change of a feed that is R3 in itself: a feed that is gone, or whose type, dataset or identity rule changes.
func feedFloor(before, after ingest.Mapping) (verdict, bool) {
	feeds := map[string]ingest.Feed{}
	for _, f := range after.Feeds {
		feeds[f.ID] = f
	}
	for _, f := range before.Feeds {
		nf, ok := feeds[f.ID]
		switch {
		case !ok:
			return verdict{R3, CodeFeedRemoved, fmt.Sprintf("the feed %s is removed; the objects of the type %s are no longer fed by it", f.ID, f.ObjectType), true, true}, true
		case nf.ObjectType != f.ObjectType || !reflect.DeepEqual(nf.Identity, f.Identity) || !reflect.DeepEqual(nf.Identifiers, f.Identifiers) || nf.Dataset != f.Dataset:
			return verdict{R3, CodeIdentityRule, fmt.Sprintf("the identity rule, the type or the dataset of the feed %s changes; objects may be told apart or joined differently", f.ID), true, true}, true
		}
	}
	return verdict{}, false
}

// classifyQuery grades a saved query: it changes no result in the KG, and it is run by a caller in the role of the caller's grade, so a new or changed one
// is R1 (a person looks at what a caller may run), and one that is removed is R2 (a caller of it, an agent's tool for one, stops working).
func classifyQuery(e definitions.BranchEntry) verdict {
	if e.Op == definitions.OpRemove {
		return verdict{R2, CodeQueryRemoved, "a saved query is removed; what calls it stops working", false, false}
	}
	return verdict{R1, CodeQueryDefinition, "a saved query is added or changed; no result in the KG changes", false, false}
}

// classifyEdge grades an edge definition: a new one only adds a view to the query schema (R1); one that changes or goes may break the saved queries and the
// graph functions that name its view (R2).
func classifyEdge(e definitions.BranchEntry) verdict {
	if e.Op == definitions.OpAdd {
		return verdict{R1, CodeEdgeAdded, "an edge definition is added; it becomes a view of the query schema of every KG", false, false}
	}
	return verdict{R2, CodeEdgeChanged, "an edge definition is changed or removed; the queries that name its view may break", false, false}
}

// classifyObjective grades an objective (ADR-0203): a new one only adds a judgement and changes nothing in the KG (R1); one that is changed or removed may
// loosen what the health of a feed, a type or an attribute is held to, and what the alerts that follow it see, so a person looks at it (R2).
func classifyObjective(e definitions.BranchEntry) verdict {
	if e.Op == definitions.OpAdd {
		return verdict{R1, CodeObjectiveAdded, "an objective is added; the health of its target is judged by it and no result in the KG changes", false, false}
	}
	return verdict{R2, CodeObjectiveChanged, "an objective is changed or removed; what the health of its target is held to changes", false, false}
}

// classifyAlertRule grades a rule of the alerts (ADR-0216): a new one only adds a way to tell and changes nothing in the KG (R1). One that is changed or removed,
// and one that turns off or takes the place of a rule the product brings, may stop an alert from reaching the owner it reaches now, so a person looks at it (R2).
// A body that cannot be read as a rule is R3.
func classifyAlertRule(e definitions.BranchEntry) verdict {
	if e.Op != definitions.OpAdd {
		return verdict{R2, CodeAlertRuleChanged, "an alert rule is changed or removed; an alert may stop reaching the owner it reaches now", false, false}
	}
	rule, problems := alert.ParseRule(e.Body)
	if len(problems) > 0 {
		return unreadable(e, errors.New(problems[0].String()))
	}
	if !rule.Enabled {
		return verdict{R2, CodeAlertRuleOff, "an alert rule is added that is turned off; what it names is not told", false, false}
	}
	for _, b := range alert.Builtin() {
		if b.ID == rule.ID {
			return verdict{R2, CodeAlertRuleChanged, "an alert rule takes the place of a rule the product brings; the alerts it matches may go to another owner", false, false}
		}
	}
	return verdict{R1, CodeAlertRuleAdded, "an alert rule is added; the alerts it matches go to its route and no result in the KG changes", false, false}
}

// wideMessage says the size of a wide reach, and how many saved queries and edge definitions read what it reaches (they are not counted in it).
func wideMessage(reach Reach, lim Limits) string {
	msg := fmt.Sprintf("the change reaches %d type(s) and %d dependent item(s), more than %d and %d", len(reach.Types), len(reach.Dependents), lim.WideTypes, lim.WideDependents)
	if n := len(reach.Queries); n > 0 {
		msg += fmt.Sprintf("; %d saved query or edge definition item(s) read it (not counted)", n)
	}
	return msg
}

// propertyVerdict grades what happens to the properties an overlay had: one that is gone, less sensitive or newly a scope key is R3, one that is more sensitive
// or no longer a scope key is R2 (ADR-0208, ADR-0217). done is false when none of these happens.
func propertyVerdict(before, after model.Overlay) (v verdict, done bool) {
	now := map[model.PropertyID]model.Property{}
	for _, p := range after.Properties {
		now[p.ID] = p
	}
	raised, off := "", ""
	for _, p := range before.Properties {
		np, ok := now[p.ID]
		if v, done := propertyChange(p, np, ok); done {
			return v, true
		}
		if raised == "" && sensitivityRank(np.EffectiveSensitivity()) > sensitivityRank(p.EffectiveSensitivity()) {
			raised = fmt.Sprintf("the sensitivity of the property %s is raised from %s to %s", p.Name, p.EffectiveSensitivity(), np.EffectiveSensitivity())
		}
		if off == "" && p.ScopeKey && !np.ScopeKey {
			off = p.Name
		}
	}
	if name := newScopeKey(before, after); name != "" {
		return scopeKeyOn(name), true
	}
	return tighterVerdict(raised, off)
}

// newScopeKey is the name of a property that is new and a scope key from the start, which is as much a switch on as one that was switched on; "" when none is.
func newScopeKey(before, after model.Overlay) string {
	had := map[model.PropertyID]bool{}
	for _, p := range before.Properties {
		had[p.ID] = true
	}
	for _, p := range after.Properties {
		if !had[p.ID] && p.ScopeKey {
			return p.Name
		}
	}
	return ""
}

// propertyChange is the verdict of one property that was there before: R3 when it is gone, less sensitive or newly a scope key.
func propertyChange(p, np model.Property, ok bool) (verdict, bool) {
	switch {
	case !ok:
		return verdict{R3, CodePropertyGone, fmt.Sprintf("the property %s is removed", p.Name), true, true}, true
	case sensitivityRank(np.EffectiveSensitivity()) < sensitivityRank(p.EffectiveSensitivity()):
		return verdict{R3, CodeSensitivityDown, fmt.Sprintf("the sensitivity of the property %s is lowered from %s to %s", p.Name, p.EffectiveSensitivity(), np.EffectiveSensitivity()), true, true}, true
	case np.ScopeKey && !p.ScopeKey:
		return scopeKeyOn(p.Name), true
	}
	return verdict{}, false
}

// tighterVerdict is the R2 of what closes something: a raised sensitivity (raised says how) or a property that is no scope key any more (off names it).
func tighterVerdict(raised, off string) (verdict, bool) {
	if raised != "" {
		// R2 and not R1 (ADR-0208): what a caller below the new grade sees of the property is taken away (and a saved query that read it at the lower grade is
		// prepared again at a higher one), and a copy of the KG that is kept outside it keeps the values it took in while the property was less sensitive (the
		// server makes such a copy again at once, ADR-0217). A person looks at it, and the first run of what it reaches waits for its review.
		return verdict{R2, CodeSensitivityUp, raised + "; callers below the new grade stop seeing it, and the copies outside the KG are made again", false, true}, true
	}
	if off != "" {
		// R2 (ADR-0217): a grant that names the property as an object condition covers the type no more, so its holders lose every object of it, and one whose
		// only condition it was is refused outright by the scoped reads. That closes what was open (as a raised sensitivity does), so it is not R3, but it is an
		// outage for those holders that nothing else announces: a person looks at it.
		return verdict{R2, CodeScopeKeyOff, fmt.Sprintf("the property %s is no longer a scope key; grants with an object condition on it stop covering the type, and their holders lose its objects", off), false, true}, true
	}
	return verdict{}, false
}

// scopeKeyOn is the verdict of a property that becomes a scope key (or is one from the start). R3 and a floor (ADR-0217): a grant may name a property as an object
// condition before it is a scope key (it covers nothing then), so switching it on makes every grant that names it start to cover rows, which its holders read
// from then on and nobody was told of. That opens what was closed, as lowering a sensitivity does.
func scopeKeyOn(name string) verdict {
	return verdict{R3, CodeScopeKeyOn, fmt.Sprintf("the property %s becomes a scope key; grants with an object condition on it start to cover the objects whose value fits, so who reads what changes", name), true, true}
}

// firstScopeKey is the name of the first property of an overlay that is a scope key, or "".
func firstScopeKey(o model.Overlay) string {
	for _, p := range o.Properties {
		if p.ScopeKey {
			return p.Name
		}
	}
	return ""
}
