package kgread

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The decision of a person about a candidate (ADR-0242 decision 5): the service reads the candidate as the caller does and makes the row of the exceptions the decision is. It
// writes nothing; the route puts the row through the one write flow of the definitions (ADR-0245).

// DuplicateKeyReader is what a place that keeps the candidates also gives when it can read the objects of the KG: the strong keys the objects hold now. A book without it
// gives a decision no keys (the row is found by the ids of the objects alone).
type DuplicateKeyReader interface {
	StrongKeys(ctx context.Context, kg graph.KGID, typeID model.ObjectTypeID, ids ...graph.ObjectID) ([]duplicates.ExceptionKey, error)
}

// DuplicateDecision is what a person says of a candidate.
type DuplicateDecision struct {
	// Verdict is same or different; Survivor, for same, is the object that stays (empty lets the rule of the ADR choose); Reason is why.
	Verdict, Survivor, Reason string
	// KeyAssignments give the key lines a split cannot tell the owner of to a side (ADR-0255 decision 4); only a decision of different has them.
	KeyAssignments []DuplicateKeyAssignment
}

// DuplicateKeyAssignment gives one key line, by its reference, to one of the two objects of the pair.
type DuplicateKeyAssignment struct {
	Line  string `json:"line"`
	Keeps string `json:"keeps"`
}

// assignmentRows are the assignments as the row of a decision keeps them.
func assignmentRows(list []DuplicateKeyAssignment) []duplicates.KeyAssignment {
	var out []duplicates.KeyAssignment
	for _, a := range list {
		out = append(out, duplicates.KeyAssignment{Line: a.Line, Keeps: a.Keeps})
	}
	return out
}

// DuplicateSplitScout is what a place that applies the decisions also gives: the key lines of a merge (the object retired went into the object into), each with the object the split gives it to. A book without it gives no line, and a decision cannot assign any.
type DuplicateSplitScout interface {
	// ParentMerge is the absorbed object of the merge of the parents that made the merge of the two objects, when that merge of the parents stands; else empty.
	ParentMerge(ctx context.Context, kg graph.KGID, a, b string) (string, error)
	MergeKeyLines(ctx context.Context, kg graph.KGID, retired, into string) ([]duplicates.KeyLine, error)
}

// DuplicateRecordScout is what a place that keeps decisions also gives: the representative records of the two objects of a pair, by which the identification finds the
// objects again after their keys changed (ADR-0266 decision 4). A book without it gives none.
type DuplicateRecordScout interface {
	Representatives(ctx context.Context, kg graph.KGID, a, b string) ([]duplicates.ExceptionRecord, error)
}

// DuplicateDraft is the row a decision makes, with the candidate it is of and what the merge would do.
type DuplicateDraft struct {
	Item     DuplicateItem
	Row      duplicates.ExceptionRow
	TypeName string
	// Preview is what the merge would do (MergePreview).
	Preview map[string]any
}

// DuplicateDraft makes the row of the decision for a candidate the caller reads both objects of. The pair must be two objects that are there: a decision about an
// object that is gone is a conflict, not a row.
func (s *Service) DuplicateDraft(ctx context.Context, req Request, id string, d DuplicateDecision) (Result[DuplicateDraft], *Problem) {
	got, p := s.DuplicateGet(ctx, req, id)
	if p != nil {
		return Result[DuplicateDraft]{}, p
	}
	return s.draftOf(ctx, req, got, d, true)
}

// draftOf makes the row of a decision about the pair of a candidate read as the caller reads it. A revert does not need both objects read: the absorbed one is not live (needBoth false).
func (s *Service) draftOf(ctx context.Context, req Request, got Result[DuplicateItem], d DuplicateDecision, needBoth bool) (Result[DuplicateDraft], *Problem) {
	var zero Result[DuplicateDraft]
	it := got.Data
	if needBoth && (it.Objects[0] == nil || it.Objects[1] == nil) {
		return zero, &Problem{Code: "conflict.state_not_allowed", Params: map[string]any{"resource": "duplicate_candidate", "id": it.Candidate.ID, "reason": "object_gone", "fix": fixObjectGone}}
	}
	if p := checkDecision(it.Candidate, d); p != nil {
		return zero, p
	}
	if p := s.checkParentMerge(ctx, req, it.Candidate, d); p != nil {
		return zero, p
	}
	if p := s.checkAssignments(ctx, req, it.Candidate, d); p != nil {
		return zero, p
	}
	keys, p := s.strongKeys(ctx, req, it.Candidate)
	if p != nil {
		return zero, p
	}
	row, err := duplicates.DecisionRow(it.Candidate, d.Verdict, d.Survivor, strings.TrimSpace(d.Reason), keys)
	if err != nil {
		return zero, &Problem{Code: "invalid_input.field", Params: map[string]any{"field": "verdict"}}
	}
	row.KeyAssignments = assignmentRows(d.KeyAssignments)
	if p := s.representativesOf(ctx, req, it.Candidate, &row); p != nil {
		return zero, p
	}
	out := DuplicateDraft{Item: it, Row: row, TypeName: it.TypeName, Preview: s.MergePreview(it)}
	return Result[DuplicateDraft]{Data: out, Meta: got.Meta, Reads: got.Reads, Count: got.Count}, nil
}

// representativesOf puts the representative records of the two objects in the row.
func (s *Service) representativesOf(ctx context.Context, req Request, c duplicates.Candidate, row *duplicates.ExceptionRow) *Problem {
	sc, ok := s.Duplicates.(DuplicateRecordScout)
	if !ok {
		return nil
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return p
	}
	records, err := sc.Representatives(ctx, kg, c.A.String(), c.B.String())
	if err != nil {
		return s.Refuse(req, err)
	}
	row.Records = records
	return nil
}

// fixObjectGone is what to do about a decision or a revert whose object is not there.
const fixObjectGone = "One of the two objects is not in the KG now. Read the sources that report it again, or take a candidate of two objects that are there."

// checkParentMerge refuses a decision of different about two children that are one because their parents are merged: they have one key under one parent (ADR-0265).
func (s *Service) checkParentMerge(ctx context.Context, req Request, c duplicates.Candidate, d DuplicateDecision) *Problem {
	sc, ok := s.Duplicates.(DuplicateSplitScout)
	if !ok || d.Verdict != duplicates.VerdictDifferent {
		return nil
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return p
	}
	parent, err := sc.ParentMerge(ctx, kg, c.A.String(), c.B.String())
	if err != nil {
		return s.Refuse(req, err)
	}
	if parent == "" {
		return nil
	}
	params := map[string]any{"resource": "duplicate_candidate", "id": c.ID, "reason": "parent_merged_first",
		"fix": duplicates.FixOf(duplicates.ApplyProblem{Kind: duplicates.ProblemMergeRefused, Location: duplicates.RefusedParentMerged})}
	if event := s.mergeEventOf(ctx, req, parent); event != "" {
		params["revert_first"] = event
	}
	return &Problem{Code: "conflict.state_not_allowed", Params: params}
}

// mergeEventOf is the id of the newest merge in which the object went into another, empty when the caller cannot be told.
func (s *Service) mergeEventOf(ctx context.Context, req Request, retired string) string {
	book, p := s.ReadyIdentityEvents()
	if p != nil {
		return ""
	}
	all, p := s.eventsOf(ctx, req, book)
	if p != nil {
		return ""
	}
	for _, n := range all {
		if n.ev.Kind == graph.EventMerge && n.ev.Retired.String() == retired {
			return n.id
		}
	}
	return ""
}

// checkAssignments judges the key lines a decision gives to a side: a decision that gives none is as it was (a split that cannot tell a line is refused when it is applied, and says
// which); one that gives some gives each line once, to one of the two objects, and only lines of the merge, and gives every line the split cannot tell the owner of. The lines
// that are told may be given too: an assignment is the last word for any line. The refusal names the lines.
func (s *Service) checkAssignments(ctx context.Context, req Request, c duplicates.Candidate, d DuplicateDecision) *Problem {
	if len(d.KeyAssignments) == 0 {
		return nil
	}
	if d.Verdict != duplicates.VerdictDifferent {
		return &Problem{Code: "invalid_input.field", Params: map[string]any{"field": "key_assignments", "reason": "only_with_different"}}
	}
	lines, p := s.mergeKeyLines(ctx, req, c)
	if p != nil {
		return p
	}
	if assignmentsFit(lines, d.KeyAssignments, c) {
		return nil
	}
	return &Problem{Code: "invalid_input.field", Params: map[string]any{"field": "key_assignments", "reason": "assign_each_unclear_line_once", "key_lines": unclearOf(lines)}}
}

// assignmentsFit says the assignments give each line at most once, only lines of the merge, each to one of the two objects of the pair, and every line nothing tells the owner of.
func assignmentsFit(lines []duplicates.KeyLine, list []DuplicateKeyAssignment, c duplicates.Candidate) bool {
	known, need := map[string]bool{}, map[string]bool{}
	for _, l := range lines {
		known[l.Line] = true
		need[l.Line] = l.Owner == nil
	}
	given := map[string]bool{}
	for _, a := range list {
		if given[a.Line] || !known[a.Line] || (a.Keeps != c.A.String() && a.Keeps != c.B.String()) {
			return false
		}
		given[a.Line] = true
	}
	for line, must := range need {
		if must && !given[line] {
			return false
		}
	}
	return true
}

// unclearOf are the lines of a merge that nothing tells the owner of.
func unclearOf(lines []duplicates.KeyLine) []duplicates.KeyLine {
	out := []duplicates.KeyLine{}
	for _, l := range lines {
		if l.Owner == nil {
			out = append(out, l)
		}
	}
	return out
}

// RevertRetryRefused is the refusal of a revert that proposes what is held already (nothing to propose) without giving the key lines the split of the merge is stopped at: the
// answer "unchanged" would tell a person who asks again that the split is on its way, when it is blocked and waits for them. It names the lines, as a decision that gives them
// wrongly is refused with them. A pair whose split is not stopped at any line has none.
func (s *Service) RevertRetryRefused(ctx context.Context, req Request, c duplicates.Candidate) *Problem {
	all, p := s.mergeKeyLines(ctx, req, c)
	if p != nil {
		return p
	}
	lines := unclearOf(all)
	if len(lines) == 0 {
		return nil
	}
	return &Problem{Code: "invalid_input.field", Params: map[string]any{"field": "key_assignments", "reason": "assign_each_unclear_line_once", "key_lines": lines}}
}

// mergeKeyLines are the key lines of the merge of the pair of a candidate, each with the object the split gives it to; none when the two are not merged.
func (s *Service) mergeKeyLines(ctx context.Context, req Request, c duplicates.Candidate) ([]duplicates.KeyLine, *Problem) {
	sc, ok := s.Duplicates.(DuplicateSplitScout)
	if !ok {
		return nil, nil
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return nil, p
	}
	for _, pair := range [][2]graph.ObjectID{{c.A, c.B}, {c.B, c.A}} {
		lines, err := sc.MergeKeyLines(ctx, kg, pair[0].String(), pair[1].String())
		if err != nil {
			return nil, s.Refuse(req, err)
		}
		if len(lines) > 0 {
			return lines, nil
		}
	}
	return nil, nil
}

// strongKeys are the strong keys the two objects of a candidate hold now, for a book that can read them.
func (s *Service) strongKeys(ctx context.Context, req Request, c duplicates.Candidate) ([]duplicates.ExceptionKey, *Problem) {
	kr, ok := s.Duplicates.(DuplicateKeyReader)
	if !ok {
		return nil, nil
	}
	kg, p := s.duplicateKG(ctx, req)
	if p != nil {
		return nil, p
	}
	tid, err := kernel.ParseID[model.ObjectTypeKind](c.Type)
	if err != nil {
		return nil, s.Refuse(req, err)
	}
	keys, err := kr.StrongKeys(ctx, kg, tid, c.A, c.B)
	if err != nil {
		return nil, s.Refuse(req, err)
	}
	return keys, nil
}

// checkDecision judges what a person said: the verdict is one of two, the survivor one of the pair, the reason there and not too long.
func checkDecision(c duplicates.Candidate, d DuplicateDecision) *Problem {
	bad := func(field, reason string) *Problem {
		return &Problem{Code: "invalid_input.field", Params: map[string]any{"field": field, "reason": reason}}
	}
	switch d.Verdict {
	case duplicates.VerdictSame, duplicates.VerdictDifferent:
	default:
		return bad("verdict", "same_or_different")
	}
	if d.Survivor != "" && (d.Verdict != duplicates.VerdictSame || (d.Survivor != c.A.String() && d.Survivor != c.B.String())) {
		return bad("survivor", "one_of_the_pair_when_same")
	}
	if n := len([]rune(strings.TrimSpace(d.Reason))); n == 0 || n > duplicates.MaxReason {
		return bad("reason", "needed_and_short")
	}
	return nil
}

// MergePreview is what putting the two objects of a candidate together would do, as far as the caller reads them: the links each would bring, the places where the two
// have a property that differs (the place and never the value), and the scope keys that differ (the merged object has one value of each, so who reads by them sees it change).
func (s *Service) MergePreview(it DuplicateItem) map[string]any {
	out := map[string]any{"links_if_absorbed": []map[string]any{}, "differing_properties": []string{}, "scope_changes": []map[string]any{}}
	if links := linksOf(it); links != nil {
		out["links_if_absorbed"] = links
	}
	if it.Objects[0] == nil || it.Objects[1] == nil {
		return out
	}
	scope := s.scopeKeyNames(it.Candidate.Type)
	var differing []string
	var changes []map[string]any
	for _, a := range it.Objects[0].Attributes {
		b, ok := attributeNamed(it.Objects[1].Attributes, a.Name)
		if !ok || a.Masked || b.Masked || equalValue(a.Value, b.Value) {
			continue
		}
		differing = append(differing, a.Name)
		if slices.Contains(scope, a.Name) {
			changes = append(changes, map[string]any{"property": a.Name})
		}
	}
	if differing != nil {
		out["differing_properties"] = differing
	}
	if changes != nil {
		out["scope_changes"] = changes
	}
	return out
}

// linksOf are the links each object of the candidate that the caller reads would bring.
func linksOf(it DuplicateItem) []map[string]any {
	var links []map[string]any
	for i, o := range it.Objects {
		if o == nil || o.LinkCounts == nil {
			continue
		}
		id := it.Candidate.A.String()
		if i == 1 {
			id = it.Candidate.B.String()
		}
		links = append(links, map[string]any{"object_id": id, "links": o.LinkCounts.Out + o.LinkCounts.In})
	}
	return links
}

func attributeNamed(list []query.AttributeValue, name string) (query.AttributeValue, bool) {
	for _, a := range list {
		if a.Name == name {
			return a, true
		}
	}
	return query.AttributeValue{}, false
}

func equalValue(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// scopeKeyNames are the names of the properties that are scope keys of the type.
func (s *Service) scopeKeyNames(typeID string) []string {
	tid, err := kernel.ParseID[model.ObjectTypeKind](typeID)
	if err != nil {
		return nil
	}
	var out []string
	for _, pid := range s.Registry.ScopeKeys(tid) {
		if ref, ok := s.Registry.Property(pid); ok {
			out = append(out, ref.Property.Name)
		}
	}
	return out
}
