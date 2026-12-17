package duplicates

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// The key lines that cannot be told apart (ADR-0255 decision 4). A key line is a row of the identification index; one that was made while two objects were merged is held by the
// object they became, and a split has to say which of the two gets it back. The split decides by where the line came from; when that does not tell, the person decides.

// LateLine is a key line that was made after a merge, in the objects of its chain, with the source whose run made it.
type LateLine struct {
	TypeNo  int
	CtxNo   int64
	SigHash string
	// Source is the id of the source whose change made the line; empty when no ingest did.
	Source string
	// Shape is the name of the key (the references of its parts joined by +) when the index kept the shape of the key with the line; empty when it did not. It is never a value.
	Shape string
}

// Ref is the reference of the line that a person names it by: stable (the same for the same line) and no value.
func (l LateLine) Ref() string { return LineRef(l.TypeNo, l.CtxNo, l.SigHash) }

// LineRef is the reference of a key line: kl- and sixteen hexadecimal characters of a hash of the line's place in the index. It is not the signature of the key, so the
// signature, which a value makes, is not told.
func LineRef(typeNo int, ctxNo int64, sigHash string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("key_line\x00%d\x00%d\x00%s", typeNo, ctxNo, sigHash)))
	return "kl-" + hex.EncodeToString(sum[:8])
}

// HeldLine is a key line the objects of a chain hold: Moved says the record of the merge has it (the merge moved it from the absorbed object), Late that it was made after the
// merge, and a line that is neither was the survivor's own.
type HeldLine struct {
	LateLine
	Moved, Late bool
}

// KeyLine is a key line of a merge as a person is told of it.
type KeyLine struct {
	// Line is the reference of the line (kl-...).
	Line string `json:"line"`
	// Key is the name of the key (the properties and the schemes it is made of, joined by +); empty when nothing says it (KeyReason says why).
	Key string `json:"key"`
	// KeyReason is why the name is empty: KeyValueGone when no value of the two objects, now or before the merge, makes the key (its value was changed at the source or is older).
	KeyReason string `json:"key_reason,omitempty"`
	// Sides are the two objects the line may belong to: the one that was absorbed and the one it was merged into.
	Sides []string `json:"sides"`
	// Sources are the sources whose runs made the line.
	Sources []string `json:"sources"`
	// Owner is the object the split gives the line to when nobody assigns it: by the merge and the origin of the line, or by the assignment of a decision. It is nil for a line that
	// nothing tells and nobody assigned.
	Owner *string `json:"owner"`
}

// KeyValueGone is the reason a key line has no name: the index keeps no text of the key, and no value the two objects hold now or held before the merge makes it.
const KeyValueGone = "value_gone"

// SortedLine is a line of a chain and the side it goes to in a split: Mine is true for the absorbed side. Clear is false when nothing tells and nobody assigned.
type SortedLine struct {
	HeldLine
	Mine, Clear bool
}

// Attribution is what the lines of the chain are sorted into: every line with its side, the lines of the absorbed side, and the lines that nothing tells apart and nobody has
// assigned.
type Attribution struct {
	All     []SortedLine
	Mine    []LateLine
	Unclear []LateLine
	// Names are the names of the keys, by the signature of a line (see SplitOrigin).
	Names map[string]string
}

// Attribute sorts lines made while merged (AttributeHeld of lines that are all late).
func Attribute(lines []LateLine, o SplitOrigin, assigned map[string]bool) Attribution {
	held := make([]HeldLine, len(lines))
	for i, l := range lines {
		held[i] = HeldLine{LateLine: l, Late: true}
	}
	return AttributeHeld(held, o, assigned)
}

// AttributeHeld sorts the lines the chain holds. assigned says, for a line a person assigned, whether the absorbed side keeps it (true) or the survivor side (false); an assignment
// is the last word for any line of the chain. Of the others, a line the merge moved is the absorbed side's and a line the survivor had of its own is the survivor's. A line made
// while merged is the absorbed side's when the source that made it has records only on that side, or on both sides and the key is one the values of the absorbed side's records
// make and the survivor side's do not. The survivor's side keeps a line no source made, a line the source has records for only on its side and a line only its values make. A line
// that none of this tells is unclear.
func AttributeHeld(lines []HeldLine, o SplitOrigin, assigned map[string]bool) Attribution {
	out := Attribution{Names: o.Names}
	for _, l := range lines {
		sl := SortedLine{HeldLine: l}
		if side, ok := assigned[l.Ref()]; ok {
			sl.Mine, sl.Clear = side, true
		} else {
			sl.Mine, sl.Clear = defaultSide(l, o)
		}
		out.All = append(out.All, sl)
		switch {
		case !sl.Clear:
			out.Unclear = append(out.Unclear, l.LateLine)
		case sl.Mine:
			out.Mine = append(out.Mine, l.LateLine)
		}
	}
	return out
}

// defaultSide is the side a line goes to by the merge and the origin of the line, when nobody assigns it.
func defaultSide(l HeldLine, o SplitOrigin) (mine, clear bool) {
	switch {
	case l.Moved:
		return true, true
	case !l.Late:
		return false, true
	}
	return originOf(l.LateLine, o)
}

// originOf says whether a line is the absorbed side's; clear is false when the origin does not tell.
func originOf(l LateLine, o SplitOrigin) (mine, clear bool) {
	if l.Source == "" {
		return false, true // no source made it: a change of the KG that is not an ingest
	}
	m, t := o.Absorbed.Sources[l.Source], o.Survivor.Sources[l.Source]
	switch {
	case m && !t:
		return true, true
	case !m:
		return false, true
	}
	_, inMine := o.Absorbed.Keys[l.SigHash]
	_, inTheirs := o.Survivor.Keys[l.SigHash]
	inMine, inTheirs = inMine && l.CtxNo == 0, inTheirs && l.CtxNo == 0
	switch {
	case inMine && !inTheirs:
		return true, true
	case inTheirs && !inMine:
		return false, true
	}
	return false, false
}

// OriginUnclearError is the refusal of a split for the lines that nothing tells apart: it names each of them. It is ErrOriginUnclear.
type OriginUnclearError struct {
	Lines []KeyLine
}

func (e *OriginUnclearError) Error() string { return ErrOriginUnclear.Error() }

// Is makes the error the ErrOriginUnclear it is a case of.
func (e *OriginUnclearError) Is(target error) bool { return target == ErrOriginUnclear }

// AssignmentsOf are the lines the row of a decision gives to a side of the merge rec: true is the absorbed side's. An assignment to an object that is not of the merge is left out.
func AssignmentsOf(row ExceptionRow, rec MergeRecord) map[string]bool {
	out := map[string]bool{}
	for _, a := range row.KeyAssignments {
		switch a.Keeps {
		case rec.Absorbed:
			out[a.Line] = true
		case rec.Survivor:
			out[a.Line] = false
		}
	}
	return out
}
