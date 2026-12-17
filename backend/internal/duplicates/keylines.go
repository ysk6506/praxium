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
}

// Ref is the reference of the line that a person names it by: stable (the same for the same line) and no value.
func (l LateLine) Ref() string { return LineRef(l.TypeNo, l.CtxNo, l.SigHash) }

// LineRef is the reference of a key line: kl- and sixteen hexadecimal characters of a hash of the line's place in the index. It is not the signature of the key, so the
// signature, which a value makes, is not told.
func LineRef(typeNo int, ctxNo int64, sigHash string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("key_line\x00%d\x00%d\x00%s", typeNo, ctxNo, sigHash)))
	return "kl-" + hex.EncodeToString(sum[:8])
}

// KeyLine is a key line that cannot be given to a side, as a person is told of it.
type KeyLine struct {
	// Line is the reference of the line (kl-...).
	Line string `json:"line"`
	// Key is the name of the key (the properties and the schemes it is made of, joined by +); "unknown" when the model does not name its parts.
	Key string `json:"key"`
	// Sides are the two objects the line may belong to: the one that was absorbed and the one it was merged into.
	Sides []string `json:"sides"`
	// Sources are the sources whose runs made the line.
	Sources []string `json:"sources"`
}

// Attribution is what the lines made while merged are sorted into: the lines of the absorbed side, and the lines that nothing tells apart and nobody has assigned.
type Attribution struct {
	Mine    []LateLine
	Unclear []LateLine
	// Names are the names of the keys, by the signature of a line (see SplitOrigin).
	Names map[string]string
}

// Attribute sorts the lines made while merged. assigned says, for a line a person assigned, whether the absorbed side keeps it (true) or the survivor side (false). A line is the
// absorbed side's when the source that made it has records only on that side, or on both sides and the key is one the values of the absorbed side's records make and the survivor
// side's do not. The survivor's side keeps a line no source made, a line the source has records for only on its side and a line only its values make. A line that none of
// this tells is unclear, and is given by the assignment when there is one.
func Attribute(lines []LateLine, o SplitOrigin, assigned map[string]bool) Attribution {
	out := Attribution{Names: o.Names}
	for _, l := range lines {
		mine, clear := originOf(l, o)
		if !clear {
			if side, ok := assigned[l.Ref()]; ok {
				mine, clear = side, true
			}
		}
		switch {
		case !clear:
			out.Unclear = append(out.Unclear, l)
		case mine:
			out.Mine = append(out.Mine, l)
		}
	}
	return out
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
