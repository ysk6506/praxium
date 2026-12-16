package model

import (
	"math"
	"sort"
	"strings"
)

// The kinds of verdict of the judgement of two objects (ADR-0243 decision D, ADR-0242 decision 1).
const (
	VerdictSame         = "same"
	VerdictPossiblySame = "possibly_same"
	VerdictConflict     = "conflict"
	VerdictNone         = "none"
)

// WeakKeyWeight is the weight of a weak key of an equivalence line that matches (a guess that is not measured, defaults.md).
const WeakKeyWeight = 0.9

// DefaultMinScore is the score of the weak evidence from which two objects are told as a possible duplicate (a guess that is not measured, defaults.md).
const DefaultMinScore = 0.5

// IdentityEvidence is a weak sign that two objects are one: a value they may have in common that is no key (ADR-0242 decision 1.4).
type IdentityEvidence struct {
	// ID names the sign in a verdict ("management_address").
	ID string `json:"id"`
	// Weight is how much one match is worth, above 0 and not above 1.
	Weight float64 `json:"weight"`
	// Keys are the properties or identifier schemes whose value is the sign. "name" is the name of the object.
	Keys []string `json:"keys"`
}

// EvidenceName is the key of a sign that is the name of the object.
const EvidenceName = "name"

// IdentityFacts is what is known of one object for the judgement: the values of its keys and of its signs, already tidied by the value types.
// A composite key ("pr.serialized.manufacturer+pr.serialized.serial_number") has the values of its parts joined by JoinKeyValue. The values
// that never identify anything (placeholders) and the values that too many objects share are left out by whoever builds the facts.
type IdentityFacts struct {
	Keys     map[string][]string
	Evidence map[string][]string
}

// JoinKeyValue joins the values of the parts of a composite key.
func JoinKeyValue(parts ...string) string { return strings.Join(parts, "\x1f") }

// IdentityVerdict is the result of the judgement of two objects.
type IdentityVerdict struct {
	Kind  string
	Score float64
	// Matched are the keys of the same line that matched (for same) and the signs that matched (for possibly_same).
	Matched []string
	// Differing are the strong keys of the same line that both objects have with other values (for conflict).
	Differing []string
}

// IdentityJudge judges two objects of one type with the table of the equivalence of the type.
type IdentityJudge struct {
	Type     ObjectTypeID
	Groups   [][]string
	Never    map[string]bool
	Strong   map[string]bool
	Evidence []IdentityEvidence
	MinScore float64
}

// IdentityJudgeOf makes the judge of a type from the equivalence table of the model. A type with no table has none.
func (r *Registry) IdentityJudgeOf(id ObjectTypeID) (IdentityJudge, bool) {
	for _, e := range r.defs.IdentityEquivalence {
		if e.Type != id.String() {
			continue
		}
		ot, ok := r.ObjectType(id)
		if !ok {
			return IdentityJudge{}, false
		}
		j := IdentityJudge{Type: id, Groups: e.Same, Never: map[string]bool{}, Strong: map[string]bool{}, Evidence: e.Evidence, MinScore: DefaultMinScore}
		for _, n := range e.Never {
			j.Never[n] = true
		}
		for _, k := range ot.IdentityKeys {
			if k.Strength != IdentityStrong {
				continue
			}
			if k.Scheme.String() != "" {
				j.Strong[k.Scheme.String()] = true
			}
			var parts []string
			for _, c := range k.Components {
				if c.Property.String() != "" {
					parts = append(parts, c.Property.String())
				}
			}
			if len(parts) > 0 {
				j.Strong[strings.Join(parts, "+")] = true
			}
		}
		return j, true
	}
	return IdentityJudge{}, false
}

// Judge judges two objects. The order of the two does not matter. A key of the Never list never counts. A strong key of a line that has a
// value in common with a strong key of the same line of the other object says it is the same thing (same); a weak key of the line that matches
// is a sign of weight WeakKeyWeight. Two strong keys that both objects have, in one line, with no value in common say they are two things
// (conflict, which wins over every sign). Otherwise the signs that match are added as 1 - the product of (1 - weight): a score from MinScore
// up is possibly_same.
func (j IdentityJudge) Judge(a, b IdentityFacts) IdentityVerdict {
	matched, weak, differing := j.lines(a, b)
	if len(differing) > 0 {
		return IdentityVerdict{Kind: VerdictConflict, Matched: append(matched, weak...), Differing: differing}
	}
	if len(matched) > 0 {
		return IdentityVerdict{Kind: VerdictSame, Score: 1, Matched: matched}
	}
	rest, signs := 1.0, append([]string(nil), weak...)
	if len(weak) > 0 {
		// a weak key of the line (a MAC of the management controller) that matches is a strong sign, but it is no proof
		rest *= 1 - WeakKeyWeight
	}
	for _, ev := range j.Evidence {
		if ev.Weight > 0 && intersects(a.Evidence[ev.ID], b.Evidence[ev.ID]) {
			rest *= 1 - math.Min(ev.Weight, 1)
			signs = append(signs, ev.ID)
		}
	}
	score := math.Round((1-rest)*1e6) / 1e6
	min := j.MinScore
	if min <= 0 {
		min = DefaultMinScore
	}
	if len(signs) > 0 && score >= min {
		return IdentityVerdict{Kind: VerdictPossiblySame, Score: score, Matched: uniqueSorted(signs)}
	}
	return IdentityVerdict{Kind: VerdictNone, Score: score}
}

// lines compares the keys of the lines: the keys that matched on strong keys, those that matched with a weak key, and the strong keys that differ.
func (j IdentityJudge) lines(a, b IdentityFacts) (matched, weak, differing []string) {
	for _, line := range j.Groups {
		m, w := j.lineMatches(line, a, b)
		matched, weak = append(matched, m...), append(weak, w...)
		differing = append(differing, j.lineDiffers(line, a, b)...)
	}
	return uniqueSorted(matched), uniqueSorted(weak), uniqueSorted(differing)
}

func (j IdentityJudge) lineMatches(line []string, a, b IdentityFacts) (strong, weak []string) {
	for _, ka := range line {
		for _, kb := range line {
			if j.Never[ka] || j.Never[kb] || !intersects(a.Keys[ka], b.Keys[kb]) {
				continue
			}
			if j.Strong[ka] && j.Strong[kb] {
				strong = append(strong, ka, kb)
			} else {
				weak = append(weak, ka, kb)
			}
		}
	}
	return strong, weak
}

func (j IdentityJudge) lineDiffers(line []string, a, b IdentityFacts) []string {
	var out []string
	for _, k := range line {
		if j.Strong[k] && !j.Never[k] && len(a.Keys[k]) > 0 && len(b.Keys[k]) > 0 && !intersects(a.Keys[k], b.Keys[k]) {
			out = append(out, k)
		}
	}
	return out
}

func intersects(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, v := range a {
		set[v] = true
	}
	for _, v := range b {
		if set[v] {
			return true
		}
	}
	return false
}

func uniqueSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	sort.Strings(in)
	out := in[:1]
	for _, s := range in[1:] {
		if s != out[len(out)-1] {
			out = append(out, s)
		}
	}
	return out
}
