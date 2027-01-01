package httpsource

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// scan is what reading the parent gave: the values (each is the values of one record, a type letter before each value, apart by
// \x1f), how many records had a value that is not sent, and why the read of the child must not go on when it must not.
type scan struct {
	vals    []string
	seen    map[string]struct{}
	bytes   int
	invalid int
	// why says what was wrong with the first value that is not sent (a fixed text, never the value).
	why string
	// whys counts the values that are not sent by the reason, for the warning of the run (ingest.NotSent).
	whys whyCount
	// reason is why the child is not read at all (the parent is not complete, has too many values, or a limit was reached); it is
	// the reason of a dataset that is not complete. seenNote says that the parent was read as what was seen. partial says that the
	// parent was read for the first values only (a check or a preview).
	reason, seenNote string
	partial          bool
	// notFound says that the read of the values ended with a 404; skipped is how many values of the step before were passed over for it
	// (on_not_found skip); upOf keeps, for a value, the values the step that gave it was asked with, when a path reads them (^.^.); notes and
	// upTotal, upOver say what the steps before this one did not read (ADR-0239).
	notFound bool
	skipped  int
	upOf     map[string]map[string]any
	notes    []string
	over     int
	total    int
	// err is an error that ends the read: the values of a step are more than a step may hold, or a record has too many.
	err error
}

// missed is how many values of the step before were not read for this scan: those that are not sent (invalid) and those passed over for a 404 (skipped).
// Whoever says how complete a read is counts both.
func (sc *scan) missed() int { return sc.invalid + sc.skipped }

// parentValueOverhead is what a value of a parent costs besides its bytes, counted for each value so that the limit of bytes is the
// memory held and not only the text: the text is held once and named twice (as the key of the map that drops repeats and in the
// slice that keeps the order), each with a header of 16 bytes, and the entry of the map costs about 64 bytes more (its buckets and
// its flags), so 2*16 for the headers and 64 for the entry.
const parentValueOverhead = 96

// previewParentRequests is how many requests of the parent a preview or a check sends at most (ADR-0111). Their values are the first
// ones the parent gives, so a parent whose pages keep giving the same value or none (an endless one) is not read to its end, up to
// the limit of the dataset's requests: the values read by then are what the preview or the check uses.
const previewParentRequests = 20

var intText = regexp.MustCompile(`^-?[0-9]+$`)

// typedVal is a value of a record of the parent: its text, whether it is an integer, and whether it is a value that is sent.
type typedVal struct {
	text    string
	num, ok bool
	// why says what is wrong with a value that is not ok, when it is not that the path found nothing.
	why string
}

// pickTyped reads the values of a record of the parent: a text that is not empty, or an integer (digits, with a sign). Anything else
// (an object, a boolean, 1.0, 1e3) is not a value that is sent. A path with [*] gives one for each element.
func pickTyped(vp ingest.ValuePath, rec, outer any) []typedVal {
	raw := vp.Values(rec, outer)
	out := make([]typedVal, len(raw))
	for i, v := range raw {
		switch x := v.(type) {
		case string:
			out[i] = typedVal{text: x, ok: x != ""}
		case json.Number:
			out[i] = typedVal{text: x.String(), num: true, ok: intText.MatchString(x.String())}
		}
		if out[i].ok && vp.HasTransform() {
			out[i] = transformed(vp, out[i])
		}
	}
	return out
}

// transformed passes a value through the transform of its name (from.transform): the result is a text, and no value where the transform gives none.
func transformed(vp ingest.ValuePath, v typedVal) typedVal {
	text, ok := vp.Transform(v.text)
	if !ok || text == "" {
		return typedVal{why: whyTransform}
	}
	return typedVal{text: text, ok: true}
}

// What is wrong with a value that is not sent. The texts never have the value, which the source gave.
const (
	whyNoValue   = "the path found no value, or a value that is neither a text nor an integer"
	whyTransform = "the transform of the value gave no value"
	whyLong      = "a value is empty, has a space at its ends, or is longer than 256 bytes"
	whyUp        = "a value is a step that goes up (. or ..)"
	whySlash     = "a value has a slash or a backslash, which a step of a path has not: take the last part of a link with the transform last_segment (or the part you need with match)"
	whyUnprint   = "a value has a character that is not printable ASCII"
	whyEncoded   = "a value has an encoded slash, dot or backslash (%2f, %2e, %5c), which a step of a path has not: if the encoding is still in the last segment of a link, last_segment alone does not remove it: take the part you need with the transform match, or ask the source for values that are not encoded"
	whySeparator = "a value has the separator of the batch"
)

// whyNotSent says why a value of the parent may not be sent: printable ASCII only, up to 256 bytes, and nothing that a path, a query or a body
// could read as more than one value or another place (a step that goes up, a slash, a backslash, an escaped one of those, the separator of a
// batch); "" when it may.
func whyNotSent(s, sep string) string {
	if s == "" || len(s) > ingest.ParentValueMax || s != strings.TrimSpace(s) {
		return whyLong
	}
	// A step that goes up is not sent however a server reads what is after a ';' (a parameter of the path).
	if head, _, _ := strings.Cut(s, ";"); head == "." || head == ".." {
		return whyUp
	}
	switch {
	case strings.ContainsAny(s, "/\\"):
		return whySlash
	case !printableStep(s):
		return whyUnprint
	case encodedSeparator(s):
		return whyEncoded
	case sep != "" && strings.Contains(s, sep):
		return whySeparator
	}
	return ""
}

// printableStep tells whether a text is printable ASCII with no slash and no backslash, so that it is one step of a path.
func printableStep(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c > 0x7e || c == '/' || c == '\\' {
			return false
		}
	}
	return true
}

// encodedSeparator tells whether a text has the percent-encoded form of a slash, a dot or a backslash.
func encodedSeparator(s string) bool {
	low := strings.ToLower(s)
	for _, bad := range []string{"%2f", "%2e", "%5c"} {
		if strings.Contains(low, bad) {
			return true
		}
	}
	return false
}

// previewParentCapped says whether a preview or a check has sent as many requests of the parent as it may (previewParentRequests).
func (rn *run) previewParentCapped(requests int) bool {
	return (rn.keep || rn.firstOnly) && requests >= previewParentRequests
}

// walkParent reads the pages of the parent and gives the records to add. A limit, or a parent that is not complete, is the reason
// of the scan, and an error that is not one is the error of the read.
func (rn *run) walkParent(ctx context.Context, parent ingest.Dataset, sc *scan, add func(it item) bool) error {
	st := &pwalk{at: rn.pager.first()}
	for {
		if st.requests >= rn.maxPages {
			sc.reason = "the parent has more than " + strconv.Itoa(rn.maxPages) + " pages (max_pages), so its values were not all read and no request of the dataset was made"
			return nil
		}
		if rn.previewParentCapped(st.requests) {
			sc.partial = true // the values read so far are what the preview or the check uses
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		a, err := rn.data(ctx, parent, st.at)
		if err != nil {
			return rn.scanFailed(sc, err)
		}
		st.requests++
		w, err := a.records(ctx, 0, add)
		if err != nil {
			return rn.scanFailed(sc, err)
		}
		if sc.reason != "" || w.stopped {
			return nil
		}
		more, err := rn.parentNext(ctx, sc, st, w)
		if err != nil {
			return err
		}
		if !more {
			break
		}
	}
	if sc.reason == "" {
		sc.seenNote = parentSeenNote(parent, st.missing, st.outers, st.cut, st.noLines)
	}
	return nil
}

// pwalk is where the read of the pages of the parent is, and what the pages told that the end of the read says.
type pwalk struct {
	at                     pos
	requests, seen         int
	last                   kernel.Hash
	haveLast, cut, noLines bool
	missing, outers        int
}

// parentNext takes what a page of the parent told and says whether there is a next page. It gives a reason to the scan when the
// parent is not read to its end.
func (rn *run) parentNext(ctx context.Context, sc *scan, st *pwalk, w *walked) (bool, error) {
	st.missing, st.outers, st.cut, st.noLines = st.missing+w.missing, st.outers+w.outers, st.cut || w.cut, st.noLines || w.noLines
	if st.haveLast && w.sum == st.last {
		sc.reason = "the parent gave the same answer twice in a row, so the parameters of its pages are not read by it; no request of the dataset was made"
		return false, nil
	}
	st.last, st.haveLast = w.sum, true
	sp, err := rn.pager.advance(st.at, w.reply, w.doc, w.n, st.seen+w.n)
	if err != nil {
		return false, rn.pageValueError(ctx, err)
	}
	st.seen, st.at = st.seen+w.n, sp.next
	if !sp.more && !sp.complete {
		sc.reason = "the parent was not read to its end (" + sp.reason + "), so no request of the dataset was made"
	}
	return sp.more, nil
}

// scanFailed says what a failure of reading the parent is: a limit, or a 404 of the parent, is a dataset that is not complete, and
// any other is the error of the read.
func (rn *run) scanFailed(sc *scan, err error) error {
	if le, ok := limitOf(err); ok {
		sc.reason = le.reason
		return nil
	}
	if isNotFound(err) {
		sc.reason, sc.notFound = "the parent answered 404, so no request of the dataset was made", true
		return nil
	}
	return err
}

// parentSeenNote says why the parent was read as what was seen and not as all there is, or "" when it was all.
func parentSeenNote(parent ingest.Dataset, missing, outers int, cut, noLines bool) string {
	switch {
	case missing > 0 && missing == outers:
		return "none of its records had an array where records_path opens one"
	case missing > 0 && !parent.MissingIsEmpty():
		return strconv.Itoa(missing) + " of its records had no array where records_path opens one"
	case noLines:
		return "its answer had no value at all"
	case cut:
		return "its answer ended with no mark of its end, or broke"
	}
	return ""
}
