package duplicates_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
)

func side(sources []string, keys ...string) duplicates.SplitSide {
	out := duplicates.SplitSide{Sources: map[string]bool{}, Keys: map[string]string{}}
	for _, s := range sources {
		out.Sources[s] = true
	}
	for _, k := range keys {
		out.Keys[k] = "key"
	}
	return out
}

func line(hash, source string) duplicates.LateLine {
	return duplicates.LateLine{TypeNo: 1, SigHash: hash, Source: source}
}

// [REQ-1934]
// A key line made while merged is the absorbed side's when its source has records only there, or has them on both sides and only the absorbed side's values make the key; it is
// the survivor's when its source has records only there or no source made it. A line nothing tells is unclear, and the assignment of a person gives it to a side.
func TestAKeyLineMadeWhileMergedIsToldByItsSourceOrKeyAndElseByTheAssignment(t *testing.T) {
	o := duplicates.SplitOrigin{Absorbed: side([]string{"src_x", "src_both"}, "k-mine"), Survivor: side([]string{"src_y", "src_both"}, "k-theirs")}
	lines := []duplicates.LateLine{line("h1", "src_x"), line("h2", "src_y"), line("h3", ""), line("h4", "src_both"), line("h5", "src_both"), line("h6", "src_both")}
	lines[3].SigHash, lines[4].SigHash = "k-mine", "k-theirs"
	got := duplicates.Attribute(lines, o, nil)
	var mine, unclear []string
	for _, l := range got.Mine {
		mine = append(mine, l.SigHash)
	}
	for _, l := range got.Unclear {
		unclear = append(unclear, l.SigHash)
	}
	if strings.Join(mine, " ") != "h1 k-mine" || strings.Join(unclear, " ") != "h6" {
		t.Fatalf("mine %v, unclear %v", mine, unclear)
	}

	ref := lines[5].Ref()
	for want, assigned := range map[string]map[string]bool{"h1 k-mine h6": {ref: true}, "h1 k-mine": {ref: false}} {
		got = duplicates.Attribute(lines, o, assigned)
		var hs []string
		for _, l := range got.Mine {
			hs = append(hs, l.SigHash)
		}
		if strings.Join(hs, " ") != want || len(got.Unclear) != 0 {
			t.Errorf("assigned %v: mine %v, unclear %d", assigned, hs, len(got.Unclear))
		}
	}
	if assigned := (map[string]bool{"kl-0000000000000000": true}); len(duplicates.Attribute(lines, o, assigned).Unclear) != 1 {
		t.Error("an assignment of a line that is not there gives another line to a side")
	}
}

// [REQ-1934]
// Every line the chain holds is sorted: a line the merge moved goes back to the absorbed side and a line the survivor had of its own stays, and the assignment of a person is the last
// word for any of them.
func TestAnAssignmentOverridesTheSideOfAnyLineOfTheChain(t *testing.T) {
	o := duplicates.SplitOrigin{Absorbed: side([]string{"src_x"}), Survivor: side([]string{"src_y"})}
	moved := duplicates.HeldLine{LateLine: line("m", ""), Moved: true}
	own := duplicates.HeldLine{LateLine: line("o", "")}
	late := duplicates.HeldLine{LateLine: line("l", "src_y"), Late: true}
	held := []duplicates.HeldLine{moved, own, late}
	sides := func(got duplicates.Attribution) string {
		var out []string
		for _, l := range got.All {
			switch {
			case !l.Clear:
				out = append(out, l.SigHash+"=?")
			case l.Mine:
				out = append(out, l.SigHash+"=R")
			default:
				out = append(out, l.SigHash+"=S")
			}
		}
		return strings.Join(out, " ")
	}
	if got := sides(duplicates.AttributeHeld(held, o, nil)); got != "m=R o=S l=S" {
		t.Fatalf("by the merge and the origin: %s", got)
	}
	assigned := map[string]bool{moved.Ref(): false, own.Ref(): true, late.Ref(): true}
	got := duplicates.AttributeHeld(held, o, assigned)
	if s := sides(got); s != "m=S o=R l=R" || len(got.Mine) != 2 || len(got.Unclear) != 0 {
		t.Fatalf("assigned: %s mine %d", s, len(got.Mine))
	}
}

// [REQ-1934]
// The reference of a key line is the same for the same line, different for another, and tells nothing of the value but its place in the index.
func TestTheReferenceOfAKeyLineIsStable(t *testing.T) {
	a, b := duplicates.LineRef(3, 0, "abcd"), duplicates.LineRef(3, 0, "abce")
	if a != duplicates.LineRef(3, 0, "abcd") || a == b || a == duplicates.LineRef(4, 0, "abcd") || a == duplicates.LineRef(3, 7, "abcd") {
		t.Fatalf("references: %s %s", a, b)
	}
	if len(a) != 19 || !strings.HasPrefix(a, "kl-") || strings.Contains(a, "abcd") {
		t.Fatalf("the reference: %s", a)
	}
}

// [REQ-1934]
// A row gives key lines to a side only as a decision of different, each line once, to one of its two objects, and by a reference of the form kl-; and the row keeps them in order.
func TestTheKeyAssignmentsOfARowAreJudgedAndKeptInOrder(t *testing.T) {
	a, b := "obj_0123456789abcdef0123456789abcdef", "obj_ffffffffffffffffffffffffffffffff"
	good := duplicates.ExceptionRow{Pair: []string{a, b}, Verdict: duplicates.VerdictDifferent, Reason: "r", KeyAssignments: []duplicates.KeyAssignment{{Line: "kl-bbbbbbbbbbbbbbbb", Keeps: b}, {Line: "kl-aaaaaaaaaaaaaaaa", Keeps: a}}}
	doc := duplicates.ExceptionsDoc{Type: "T", Rows: []duplicates.ExceptionRow{good}}
	if p := doc.Check(); len(p) != 0 {
		t.Fatalf("problems: %+v", p)
	}
	n := doc.Normalize().Rows[0].KeyAssignments
	if n[0].Line != "kl-aaaaaaaaaaaaaaaa" || n[1].Line != "kl-bbbbbbbbbbbbbbbb" {
		t.Errorf("the order: %+v", n)
	}
	bad := map[string]duplicates.ExceptionRow{
		"same":       {Pair: good.Pair, Verdict: duplicates.VerdictSame, Reason: "r", KeyAssignments: good.KeyAssignments[:1]},
		"twice":      {Pair: good.Pair, Verdict: duplicates.VerdictDifferent, Reason: "r", KeyAssignments: []duplicates.KeyAssignment{good.KeyAssignments[0], good.KeyAssignments[0]}},
		"third":      {Pair: good.Pair, Verdict: duplicates.VerdictDifferent, Reason: "r", KeyAssignments: []duplicates.KeyAssignment{{Line: "kl-aaaaaaaaaaaaaaaa", Keeps: "obj_3"}}},
		"not a ref":  {Pair: good.Pair, Verdict: duplicates.VerdictDifferent, Reason: "r", KeyAssignments: []duplicates.KeyAssignment{{Line: "SN-1", Keeps: a}}},
		"upper case": {Pair: good.Pair, Verdict: duplicates.VerdictDifferent, Reason: "r", KeyAssignments: []duplicates.KeyAssignment{{Line: "kl-AAAAAAAAAAAAAAAA", Keeps: a}}},
		"short ref":  {Pair: good.Pair, Verdict: duplicates.VerdictDifferent, Reason: "r", KeyAssignments: []duplicates.KeyAssignment{{Line: "kl-aaaa", Keeps: a}}},
	}
	for what, r := range bad {
		p := duplicates.ExceptionsDoc{Type: "T", Rows: []duplicates.ExceptionRow{r}}.Check()
		if len(p) == 0 || p[0].Code != duplicates.CodeAssignment {
			t.Errorf("%s: %+v", what, p)
		}
	}
}
