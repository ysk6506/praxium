package duplicates

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The exceptions of identity are the decisions of people about pairs of objects (ADR-0242 decision 3): one item of the kind identity_exceptions for each object type,
// a list of rows, each row the verdict of one pair. The item is a document of the definitions, so it goes through the one write flow (draft, check, proposal,
// approval, merge) and is read back as a document; a person writes it by deciding a candidate, never by hand.

// The verdicts of a row.
const (
	// VerdictSame is the decision that the two objects are one thing: the merge puts them together.
	VerdictSame = "same"
	// VerdictDifferent is the decision that the two are two things: they are never put together and the pair is never raised again.
	VerdictDifferent = "different"
)

// ItemPrefix is the prefix of the id of an item of the exceptions of a type: ix. and the name of the type.
const ItemPrefix = "ix."

// MaxReason is the most characters a reason holds.
const MaxReason = 1000

// MaxRows is the most rows one item holds; an item is a document that is read whole, so it has a bound.
const MaxRows = 20000

// MaxKeysPerRow is the most keys a row keeps of its two objects.
const MaxKeysPerRow = 16

// MaxRecordsPerObject is the most representative records a row keeps of one object.
const MaxRecordsPerObject = 4

// ExceptionKey is a strong key of one of the two objects of a row: the name of the scheme and the value. A key of the identification is open (not sensitive), so it is
// kept in the row, and a KG that is built again finds the pair by it without the ids of the objects.
type ExceptionKey struct {
	// Object is the id of the object of the pair that has the key.
	Object string `json:"object"`
	// Scheme is the name of the identifier scheme of the key (serial_number, hostname).
	Scheme string `json:"scheme"`
	// Value is the value of the key, tidied by the scheme.
	Value string `json:"value"`
}

// ExceptionRecord is a representative record of one of the two objects of a row (ADR-0266 decision 4): a record that gave the key the id of the object was made of when the
// decision was proposed. The server writes it; it finds the object by the record after the values of its keys changed. It holds no value of the source.
type ExceptionRecord struct {
	// Object is the id of the object of the pair the record was under.
	Object string `json:"object"`
	// Feed is the id of the feed that reads the record.
	Feed string `json:"feed"`
	// Hash is the hex of the first 16 bytes of the SHA-256 of the source id, the dataset and the original key of the record.
	Hash string `json:"hash"`
}

// ExceptionRow is the decision of one pair of objects.
type ExceptionRow struct {
	// Pair is the ids of the two objects, the smaller first; the pair is the key of the row.
	Pair []string `json:"pair"`
	// Verdict is same (the two are one thing) or different (they are two things).
	Verdict string `json:"verdict"`
	// Survivor is the object that stays when the verdict is same; empty means the one that was made first (the smaller id when both were made at once).
	Survivor string `json:"survivor,omitempty"`
	// Reason is why the person decided so; it is needed and is never put in an audit line.
	Reason string `json:"reason"`
	// EvidenceRef is the id of the candidate whose evidence the person looked at.
	EvidenceRef string `json:"evidence_ref,omitempty"`
	// Keys are the strong keys of the two objects when the decision was made.
	Keys []ExceptionKey `json:"keys,omitempty"`
	// Records are the representative records of the two objects.
	Records []ExceptionRecord `json:"records,omitempty"`
	// KeyAssignments say, for a decision of different that splits a merge, which of the two objects keeps each key line that the split cannot tell the owner of by itself.
	KeyAssignments []KeyAssignment `json:"key_assignments,omitempty"`
}

// KeyAssignment gives one key line, by its reference (kl-...), to one of the two objects of the pair: the line goes back to the absorbed object or stays with the survivor.
type KeyAssignment struct {
	// Line is the reference of the key line the refusal of the split named.
	Line string `json:"line"`
	// Keeps is the id of the object of the pair that holds the line.
	Keeps string `json:"keeps"`
}

// ExceptionsDoc is the document of the item of the exceptions of one object type.
type ExceptionsDoc struct {
	// Type is the name of the object type the decisions are about; it is the name of the item.
	Type string `json:"type"`
	// Rows are the decisions, sorted by pair.
	Rows []ExceptionRow `json:"rows"`
}

// The codes of the problems of the document.
const (
	CodeBody        = "identity_exceptions.body.invalid"
	CodeUnknownKey  = "identity_exceptions.field.unknown"
	CodeFieldType   = "identity_exceptions.field.type"
	CodeType        = "identity_exceptions.type.required"
	CodeTypeName    = "identity_exceptions.type.name_mismatch"
	CodePair        = "identity_exceptions.row.pair"
	CodeVerdict     = "identity_exceptions.row.verdict"
	CodeSurvivor    = "identity_exceptions.row.survivor"
	CodeReason      = "identity_exceptions.row.reason"
	CodeEvidenceRef = "identity_exceptions.row.evidence_ref"
	CodeRowKey      = "identity_exceptions.row.key"
	CodeRowRecord   = "identity_exceptions.row.record"
	CodeAssignment  = "identity_exceptions.row.key_assignment"
	CodeDuplicate   = "identity_exceptions.row.duplicate"
	CodeTooMany     = "identity_exceptions.rows.too_many"
	CodeTypeUnknown = "identity_exceptions.type.unknown"
)

// Problem is one thing wrong in a document: where, what and the values its sentence is made of.
type Problem struct {
	Pointer string
	Code    string
	Params  map[string]any
	Message string
}

// ParseExceptions reads the body of an item and judges it by itself (what needs no other item). The document it gives is in the order of the rows.
func ParseExceptions(body []byte) (ExceptionsDoc, []Problem) {
	var doc ExceptionsDoc
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		ptr, reason, params := kernel.DecodeProblem(err)
		code := map[string]string{"unknown_field": CodeUnknownKey, "type": CodeFieldType}[reason]
		if code == "" {
			code = CodeBody
		}
		return doc, []Problem{{Pointer: ptr, Code: code, Params: params, Message: "the body is not the document of the exceptions of identity: " + err.Error()}}
	}
	if _, err := dec.Token(); err == nil {
		return doc, []Problem{{Code: CodeBody, Params: map[string]any{}, Message: "the body has text after the JSON value"}}
	}
	return doc, doc.Check()
}

// Check judges a document by itself.
func (d ExceptionsDoc) Check() []Problem {
	var out []Problem
	if strings.TrimSpace(d.Type) == "" {
		out = append(out, problem("/type", CodeType, nil, "the document says the object type its decisions are about"))
	}
	if len(d.Rows) > MaxRows {
		out = append(out, problem("/rows", CodeTooMany, map[string]any{"max": MaxRows}, fmt.Sprintf("an item holds at most %d rows", MaxRows)))
	}
	seen := map[string]bool{}
	for i, r := range d.Rows {
		out = append(out, r.check(i)...)
		if len(r.Pair) == 2 {
			key := r.Key()
			if seen[key] {
				out = append(out, problem(fmt.Sprintf("/rows/%d/pair", i), CodeDuplicate, nil, "two rows decide the same pair"))
			}
			seen[key] = true
		}
	}
	return out
}

func problem(ptr, code string, params map[string]any, msg string) Problem {
	if params == nil {
		params = map[string]any{}
	}
	return Problem{Pointer: ptr, Code: code, Params: params, Message: msg}
}

// Key is the key of a row: the two ids of its pair. A row whose pair is not two ids has no key.
func (r ExceptionRow) Key() string {
	if len(r.Pair) != 2 {
		return ""
	}
	return PairKey(r.Pair[0], r.Pair[1])
}

// PairKey is the key of the row of two objects, whatever the order they are named in.
func PairKey(a, b string) string {
	if b < a {
		a, b = b, a
	}
	return a + "|" + b
}

func (r ExceptionRow) check(i int) []Problem {
	at := func(field string) string { return fmt.Sprintf("/rows/%d/%s", i, field) }
	var out []Problem
	out = append(out, r.checkPair(at("pair"))...)
	switch r.Verdict {
	case VerdictSame, VerdictDifferent:
	default:
		out = append(out, problem(at("verdict"), CodeVerdict, map[string]any{"allowed": []string{VerdictSame, VerdictDifferent}}, "the verdict is same or different"))
	}
	if r.Survivor != "" && (r.Verdict != VerdictSame || !slices.Contains(r.Pair, r.Survivor)) {
		out = append(out, problem(at("survivor"), CodeSurvivor, nil, "the survivor is one of the two objects of a pair that is decided to be the same"))
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(r.Reason)); n == 0 || n > MaxReason {
		out = append(out, problem(at("reason"), CodeReason, map[string]any{"max": MaxReason}, fmt.Sprintf("the reason is needed and is at most %d characters", MaxReason)))
	}
	if r.EvidenceRef != "" && !strings.HasPrefix(r.EvidenceRef, "dc-") {
		out = append(out, problem(at("evidence_ref"), CodeEvidenceRef, nil, "the evidence is the id of a candidate (dc-...)"))
	}
	out = append(out, r.checkAssignments(i)...)
	out = append(out, r.checkKeys(i)...)
	return append(out, r.checkRecords(i)...)
}

func (r ExceptionRow) checkRecords(i int) []Problem {
	var out []Problem
	of := map[string]int{}
	for j, rec := range r.Records {
		of[rec.Object]++
		if !slices.Contains(r.Pair, rec.Object) || rec.Feed == "" || !validRecordHash(rec.Hash) || of[rec.Object] == MaxRecordsPerObject+1 {
			out = append(out, problem(fmt.Sprintf("/rows/%d/records/%d", i, j), CodeRowRecord, map[string]any{"max": MaxRecordsPerObject},
				fmt.Sprintf("a representative record is of one of the two objects, has a feed and a hash of 32 hexadecimal characters, and an object keeps at most %d", MaxRecordsPerObject)))
		}
	}
	return out
}

// validRecordHash says the text is sixteen bytes in lowercase hexadecimal.
func validRecordHash(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// checkAssignments refuses the key lines of a row: the computation from the records follows the decision whatever the keys are, so there is no line to give to a side
// (ADR-0266). A document of an earlier release keeps them and is read all the same (Usable).
func (r ExceptionRow) checkAssignments(i int) []Problem {
	if len(r.KeyAssignments) == 0 {
		return nil
	}
	return []Problem{problem(fmt.Sprintf("/rows/%d/key_assignments", i), CodeAssignment, nil,
		"key_assignments is not taken any more: the records of a decision follow it whatever their keys are; leave the field out")}
}

// Usable are the problems that keep a stored document from being applied: the key lines a document of an earlier release holds are not one of them.
func Usable(problems []Problem) []Problem {
	return slices.DeleteFunc(slices.Clone(problems), func(p Problem) bool { return p.Code == CodeAssignment })
}

// Hash says what the row says that the computation reads: all but why it was decided and what the person looked at.
func (r ExceptionRow) Hash() string {
	r.Reason, r.EvidenceRef, r.KeyAssignments = "", "", nil
	b, err := json.Marshal(r)
	if err != nil {
		return "" // a row of strings is always written
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

func (r ExceptionRow) checkKeys(i int) []Problem {
	var out []Problem
	if len(r.Keys) > MaxKeysPerRow {
		out = append(out, problem(fmt.Sprintf("/rows/%d/keys", i), CodeRowKey, map[string]any{"max": MaxKeysPerRow}, fmt.Sprintf("a row keeps at most %d keys", MaxKeysPerRow)))
	}
	for j, k := range r.Keys {
		if !slices.Contains(r.Pair, k.Object) || k.Scheme == "" || k.Value == "" {
			out = append(out, problem(fmt.Sprintf("/rows/%d/keys/%d", i, j), CodeRowKey, nil, "a key is of one of the two objects and has a scheme and a value"))
		}
	}
	return out
}

func (r ExceptionRow) checkPair(ptr string) []Problem {
	if len(r.Pair) != 2 {
		return []Problem{problem(ptr, CodePair, nil, "the pair is the ids of two objects")}
	}
	for _, id := range r.Pair {
		if _, err := kernel.ParseID[graph.ObjectKind](id); err != nil || !strings.HasPrefix(id, graph.PrefixObject) {
			return []Problem{problem(ptr, CodePair, nil, "the pair is the ids of two objects")}
		}
	}
	if r.Pair[0] >= r.Pair[1] {
		return []Problem{problem(ptr, CodePair, nil, "the pair is two different ids, the smaller first")}
	}
	return nil
}

// Normalize puts the rows in the order of their pairs and the keys of each row in order, so that the same decisions make the same document.
func (d ExceptionsDoc) Normalize() ExceptionsDoc {
	out := ExceptionsDoc{Type: d.Type, Rows: make([]ExceptionRow, len(d.Rows))}
	for i, r := range d.Rows {
		r.Pair = slices.Clone(r.Pair)
		r.Keys = slices.Clone(r.Keys)
		r.Records = slices.Clone(r.Records)
		sort.Slice(r.Records, func(x, y int) bool {
			a, b := r.Records[x], r.Records[y]
			return a.Object+"\x00"+a.Feed+"\x00"+a.Hash < b.Object+"\x00"+b.Feed+"\x00"+b.Hash
		})
		r.KeyAssignments = slices.Clone(r.KeyAssignments)
		sort.Slice(r.KeyAssignments, func(x, y int) bool { return r.KeyAssignments[x].Line < r.KeyAssignments[y].Line })
		sort.Slice(r.Keys, func(x, y int) bool {
			a, b := r.Keys[x], r.Keys[y]
			return a.Object+"\x00"+a.Scheme+"\x00"+a.Value < b.Object+"\x00"+b.Scheme+"\x00"+b.Value
		})
		out.Rows[i] = r
	}
	sort.SliceStable(out.Rows, func(i, j int) bool { return out.Rows[i].Key() < out.Rows[j].Key() })
	return out
}

// Marshal is the body of an item for the document: normalized, the rows always a list.
func (d ExceptionsDoc) Marshal() ([]byte, error) {
	n := d.Normalize()
	if n.Rows == nil {
		n.Rows = []ExceptionRow{}
	}
	return json.Marshal(n)
}

// Row finds the row of a pair.
func (d ExceptionsDoc) Row(a, b string) (ExceptionRow, bool) {
	key := PairKey(a, b)
	for _, r := range d.Rows {
		if r.Key() == key {
			return r, true
		}
	}
	return ExceptionRow{}, false
}

// With gives the document with the row put in place of the row of its pair (or added).
func (d ExceptionsDoc) With(row ExceptionRow) ExceptionsDoc {
	out := ExceptionsDoc{Type: d.Type}
	for _, r := range d.Rows {
		if r.Key() != row.Key() {
			out.Rows = append(out.Rows, r)
		}
	}
	out.Rows = append(out.Rows, row)
	return out.Normalize()
}

// Without gives the document without the row of the pair.
func (d ExceptionsDoc) Without(a, b string) ExceptionsDoc {
	key := PairKey(a, b)
	out := ExceptionsDoc{Type: d.Type}
	for _, r := range d.Rows {
		if r.Key() != key {
			out.Rows = append(out.Rows, r)
		}
	}
	return out.Normalize()
}

// SurvivorOf is the object of the pair that stays when the two are merged: the one the row names, else the one that was made first (made, a function that says
// the change number an object was first seen at), else the smaller id. R is the other one.
func (r ExceptionRow) SurvivorOf(made func(id string) int64) (survivor, absorbed string) {
	if len(r.Pair) != 2 {
		return "", ""
	}
	a, b := r.Pair[0], r.Pair[1]
	switch {
	case r.Survivor == a:
		return a, b
	case r.Survivor == b:
		return b, a
	}
	if made != nil {
		if ma, mb := made(a), made(b); ma != mb && ma != 0 && mb != 0 {
			if mb < ma {
				return b, a
			}
			return a, b
		}
	}
	return a, b
}
