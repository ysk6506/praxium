package duplicates_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
)

const (
	objA = "obj_00000000000000000000000000000001"
	objB = "obj_00000000000000000000000000000002"
	objC = "obj_00000000000000000000000000000003"
	objD = "obj_00000000000000000000000000000004"
)

func sameRow(a, b, reason string) duplicates.ExceptionRow {
	return duplicates.ExceptionRow{Pair: []string{a, b}, Verdict: duplicates.VerdictSame, Reason: reason}
}

func differentRow(a, b, reason string) duplicates.ExceptionRow {
	return duplicates.ExceptionRow{Pair: []string{a, b}, Verdict: duplicates.VerdictDifferent, Reason: reason}
}

func body(t *testing.T, d duplicates.ExceptionsDoc) []byte {
	t.Helper()
	b, err := d.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// [REQ-1703] The document of the exceptions of a type holds one row for each pair; a row needs a verdict, a reason and two ids in order, and a survivor only for a
// pair that is decided to be the same.
func TestExceptionsDocumentIsJudgedByItself(t *testing.T) {
	good := duplicates.ExceptionsDoc{Type: "PhysicalServer", Rows: []duplicates.ExceptionRow{sameRow(objA, objB, "one server")}}
	if _, ps := duplicates.ParseExceptions(body(t, good)); len(ps) != 0 {
		t.Fatalf("a good document: %+v", ps)
	}
	bad := map[string]struct {
		doc  string
		code string
	}{
		"no reason":             {`{"type":"T","rows":[{"pair":["` + objA + `","` + objB + `"],"verdict":"same","reason":"  "}]}`, duplicates.CodeReason},
		"pair out of order":     {`{"type":"T","rows":[{"pair":["` + objB + `","` + objA + `"],"verdict":"same","reason":"r"}]}`, duplicates.CodePair},
		"one id":                {`{"type":"T","rows":[{"pair":["` + objA + `"],"verdict":"same","reason":"r"}]}`, duplicates.CodePair},
		"verdict":               {`{"type":"T","rows":[{"pair":["` + objA + `","` + objB + `"],"verdict":"maybe","reason":"r"}]}`, duplicates.CodeVerdict},
		"survivor of different": {`{"type":"T","rows":[{"pair":["` + objA + `","` + objB + `"],"verdict":"different","survivor":"` + objA + `","reason":"r"}]}`, duplicates.CodeSurvivor},
		"survivor outside":      {`{"type":"T","rows":[{"pair":["` + objA + `","` + objB + `"],"verdict":"same","survivor":"` + objC + `","reason":"r"}]}`, duplicates.CodeSurvivor},
		"twice": {`{"type":"T","rows":[{"pair":["` + objA + `","` + objB + `"],"verdict":"same","reason":"r"},{"pair":["` + objA + `","` + objB + `"],"verdict":"different","reason":"r"}]}`,
			duplicates.CodeDuplicate},
		"no type":           {`{"rows":[]}`, duplicates.CodeType},
		"key of a stranger": {`{"type":"T","rows":[{"pair":["` + objA + `","` + objB + `"],"verdict":"same","reason":"r","keys":[{"object":"` + objC + `","scheme":"s","value":"v"}]}]}`, duplicates.CodeRowKey},
		"unknown field":     {`{"type":"T","rows":[],"extra":1}`, duplicates.CodeUnknownKey},
	}
	for name, c := range bad {
		_, ps := duplicates.ParseExceptions([]byte(c.doc))
		found := false
		for _, p := range ps {
			found = found || p.Code == c.code
		}
		if !found {
			t.Errorf("%s: want %s, got %+v", name, c.code, ps)
		}
	}
}

// [REQ-1703] The same decisions make the same document, whatever order they were made in, so two proposals that decide the same rows agree.
func TestExceptionsDocumentIsNormalized(t *testing.T) {
	a := duplicates.ExceptionsDoc{Type: "T"}.With(sameRow(objC, objD, "x")).With(differentRow(objA, objB, "y"))
	b := duplicates.ExceptionsDoc{Type: "T"}.With(differentRow(objA, objB, "y")).With(sameRow(objC, objD, "x"))
	if string(body(t, a)) != string(body(t, b)) {
		t.Fatalf("%s != %s", body(t, a), body(t, b))
	}
	if a.Rows[0].Key() != duplicates.PairKey(objA, objB) {
		t.Errorf("rows in the order of their pairs: %+v", a.Rows)
	}
	if got := a.With(sameRow(objA, objB, "changed")); len(got.Rows) != 2 || got.Rows[0].Verdict != duplicates.VerdictSame {
		t.Errorf("a decision of the same pair takes the place of the row: %+v", got.Rows)
	}
	if got := a.Without(objB, objA); len(got.Rows) != 1 {
		t.Errorf("a row is taken out by the pair in any order: %+v", got.Rows)
	}
}

// [REQ-1703] Two proposals that decide different pairs fit together; two that decide one pair in two ways are a conflict; equal changes are one change.
func TestExceptionsAreMergedByRow(t *testing.T) {
	base := duplicates.ExceptionsDoc{Type: "T"}.With(differentRow(objA, objB, "kept"))
	head := base.With(sameRow(objC, objD, "main line"))
	branch := base.With(differentRow(objA, objC, "branch"))
	merged, conflicts := duplicates.MergeExceptions(base, head, branch)
	if len(conflicts) != 0 || len(merged.Rows) != 3 {
		t.Fatalf("different pairs fit: %+v %v", merged.Rows, conflicts)
	}
	_, conflicts = duplicates.MergeExceptions(base, head, base.With(differentRow(objC, objD, "branch")))
	if len(conflicts) != 1 || conflicts[0] != duplicates.PairKey(objC, objD) {
		t.Errorf("one pair in two ways: %v", conflicts)
	}
	merged, conflicts = duplicates.MergeExceptions(base, head, head)
	if len(conflicts) != 0 || len(merged.Rows) != 2 {
		t.Errorf("equal changes are one: %+v %v", merged.Rows, conflicts)
	}
	merged, conflicts = duplicates.MergeExceptions(base, base.Without(objA, objB), head)
	if len(conflicts) != 0 || len(merged.Rows) != 1 || merged.Rows[0].Key() != duplicates.PairKey(objC, objD) {
		t.Errorf("a removal on one side and an addition on the other: %+v %v", merged.Rows, conflicts)
	}
}

// [REQ-1703] The merge of the bodies of an item (the form the definitions call) puts the changes together, and refuses what is no document or what conflicts.
func TestRebaseBodyPutsTwoProposalsTogether(t *testing.T) {
	base := duplicates.ExceptionsDoc{Type: "T"}
	head := base.With(sameRow(objA, objB, "head"))
	branch := base.With(differentRow(objC, objD, "branch"))
	out, ok := duplicates.RebaseBody(body(t, base), body(t, head), body(t, branch))
	if !ok {
		t.Fatal("different pairs are put together")
	}
	var got duplicates.ExceptionsDoc
	if err := json.Unmarshal(out, &got); err != nil || len(got.Rows) != 2 {
		t.Fatalf("%s %v", out, err)
	}
	if _, ok := duplicates.RebaseBody(nil, body(t, head), body(t, base.With(differentRow(objA, objB, "x")))); ok {
		t.Error("a new item that two proposals both added with different decisions of one pair is a conflict")
	}
	if _, ok := duplicates.RebaseBody(body(t, base), []byte("{"), body(t, branch)); ok {
		t.Error("a body that is no document is not merged")
	}
}

// [REQ-1704]
func TestAnItemWithNoRowsHasAnEmptyList(t *testing.T) {
	if strings.Count(string(body(t, duplicates.ExceptionsDoc{Type: "T"})), "[]") != 1 {
		t.Error("an item with no rows has an empty list, not null")
	}
}

// [REQ-1934]
// A row that has key lines is refused whatever it says: the records of a decision follow it whatever their keys are (ADR-0266). The row of an earlier release can still be read,
// and its lines stay in order.
func TestTheKeyAssignmentsOfARowAreJudgedAndKeptInOrder(t *testing.T) {
	a, b := "obj_0123456789abcdef0123456789abcdef", "obj_ffffffffffffffffffffffffffffffff"
	given := []duplicates.KeyAssignment{{Line: "kl-bbbbbbbbbbbbbbbb", Keeps: b}, {Line: "kl-aaaaaaaaaaaaaaaa", Keeps: a}}
	stored := duplicates.ExceptionRow{Pair: []string{a, b}, Verdict: duplicates.VerdictDifferent, Reason: "r", KeyAssignments: given}
	doc := duplicates.ExceptionsDoc{Type: "T", Rows: []duplicates.ExceptionRow{stored}}
	if p := duplicates.Usable(doc.Check()); len(p) != 0 {
		t.Fatalf("a stored row cannot be used: %+v", p)
	}
	n := doc.Normalize().Rows[0].KeyAssignments
	if n[0].Line != "kl-aaaaaaaaaaaaaaaa" || n[1].Line != "kl-bbbbbbbbbbbbbbbb" {
		t.Errorf("the order: %+v", n)
	}
	rows := map[string]duplicates.ExceptionRow{
		"different":  stored,
		"same":       {Pair: stored.Pair, Verdict: duplicates.VerdictSame, Reason: "r", KeyAssignments: given[:1]},
		"not a ref":  {Pair: stored.Pair, Verdict: duplicates.VerdictDifferent, Reason: "r", KeyAssignments: []duplicates.KeyAssignment{{Line: "SN-1", Keeps: a}}},
		"third side": {Pair: stored.Pair, Verdict: duplicates.VerdictDifferent, Reason: "r", KeyAssignments: []duplicates.KeyAssignment{{Line: "kl-aaaaaaaaaaaaaaaa", Keeps: "obj_3"}}},
	}
	for what, r := range rows {
		p := duplicates.ExceptionsDoc{Type: "T", Rows: []duplicates.ExceptionRow{r}}.Check()
		if len(p) != 1 || p[0].Code != duplicates.CodeAssignment {
			t.Errorf("%s: %+v", what, p)
		}
	}
}
