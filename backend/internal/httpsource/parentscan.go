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
	}
	return out
}

// validParentText says whether a value of the parent may be sent: printable ASCII only, up to 256 bytes, and nothing that a
// path, a query or a body could read as more than one value or another place (a step that goes up, a slash, a backslash, an
// escaped one of those, the separator of a batch).
func validParentText(s, sep string) bool {
	if s == "" || len(s) > ingest.ParentValueMax || s != strings.TrimSpace(s) {
		return false
	}
	// A step that goes up is not sent however a server reads what is after a ';' (a parameter of the path).
	if head, _, _ := strings.Cut(s, ";"); head == "." || head == ".." {
		return false
	}
	return printableStep(s) && !encodedSeparator(s) && (sep == "" || !strings.Contains(s, sep))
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

// maxValuesOfRecord is the most values one record of the step before may give (ADR-0239).
const maxValuesOfRecord = 1000

// tupleKeys is the values of a record of the parent, each tuple with its kinds (a text or an integer) joined; a path with [*] gives
// several tuples. invalid is how many tuples had a value that is not sent. A record with a path that finds nothing is one invalid tuple,
// except where the path has [*] and the array has no element, which gives no tuple.
func tupleKeys(names []string, paths map[string]ingest.ValuePath, rec, outer any, check func(name string, v typedVal) bool) (keys []string, invalid int, many bool) {
	cols := make([][]typedVal, len(names))
	total := 1
	for i, n := range names {
		vals := pickTyped(paths[n], rec, outer)
		if len(vals) == 0 && !paths[n].Star {
			vals = []typedVal{{}}
		}
		cols[i] = vals
		total *= len(vals)
		if total > maxValuesOfRecord {
			return nil, 0, true
		}
	}
	if total == 0 {
		return nil, 0, false
	}
	idx := make([]int, len(names))
	for n := 0; n < total; n++ {
		tuple, ok := make([]string, len(names)), true
		for i := range names {
			v := cols[i][idx[i]]
			if !v.ok || !check(names[i], v) {
				ok = false
				break
			}
			kind := "s"
			if v.num {
				kind = "i"
			}
			tuple[i] = kind + v.text
		}
		if ok {
			keys = append(keys, strings.Join(tuple, "\x1f"))
		} else {
			invalid++
		}
		for i := len(idx) - 1; i >= 0; i-- { // the next tuple
			if idx[i]++; idx[i] < len(cols[i]) {
				break
			}
			idx[i] = 0
		}
	}
	return keys, invalid, false
}

// scanParent reads the parent to its end, through its own pagination and its own definition, and keeps the values of its records
// (from the records with the values of the secrets taken out). It holds only the values, without repeats: at most caps of them and
// ParentBytes bytes; more is a child that is not read. need is how many values a check or a preview needs (0 for all). A parent that
// is a step of a line of steps has a parent of its own, which is read first, and so on to the first step (ADR-0239).
func (rn *run) scanParent(ctx context.Context, ds, parent ingest.Dataset, sep string, need, caps int) (*scan, error) {
	paths, err := ds.ParentValuePaths(parent)
	if err != nil {
		return nil, rn.fail(ingest.SrcInternal, "the values of the parent are not paths of its records", nil)
	}
	names := sortedValueNames(ds)
	saved, savedMax, savedUnit, savedScan := rn.pager, rn.maxPages, rn.unit, rn.inScan
	defer func() { rn.pager, rn.maxPages, rn.unit, rn.inScan = saved, savedMax, savedUnit, savedScan }()
	rn.unit = nil
	sc := &scan{seen: map[string]struct{}{}}
	track := rn.trackUp || tracksUp(paths)
	if track {
		sc.upOf = map[string]map[string]any{}
	}
	stepErr := strings.Contains(ds.Parent.Dataset, ".")
	followName := ""
	if ds.Request != nil {
		followName = followVar(ds.Request.Follow)
	}
	sent := requestVars(ds)
	check := func(name string, v typedVal) bool {
		switch {
		case name == followName:
			return !v.num && rn.followValid(v.text)
		case sent != nil && !sent[name]:
			return len(v.text) <= maxFollowBytes // carried to a step after this one, and never sent
		}
		return validParentText(v.text, sep)
	}
	add := func(it item, ctxOf map[string]any) bool {
		rec := rn.cleanValue(it.rec)
		if it.expanded && it.elem == 0 {
			rn.cleanValue(it.outer)
		}
		var outer any = ctxOf
		if it.expanded {
			outer = it.outer
		}
		keys, invalid, many := tupleKeys(names, paths, rec, outer, check)
		if many {
			sc.err = rn.fail(ingest.SrcResponseFormat, "a record of the step gave more than "+strconv.Itoa(maxValuesOfRecord)+" values (source.step_values_limit)", nil)
			return false
		}
		sc.invalid += invalid
		for _, key := range keys {
			if _, dup := sc.seen[key]; dup {
				continue
			}
			if need == 0 && (len(sc.vals) >= caps || sc.bytes+len(key)+parentValueOverhead > rn.r.ceil.ParentBytes) {
				reason := "the parent has more distinct values than " + strconv.Itoa(caps) + " (parent.max_requests times the size of a batch, at most " + strconv.Itoa(rn.r.ceil.ParentValues) + ") or more than " + strconv.Itoa(rn.r.ceil.ParentBytes) + " bytes of them, so no request of the dataset was made"
				if stepErr {
					sc.err = rn.fail(ingest.SrcResponseFormat, "the values of the step are more than a step may hold: "+strconv.Itoa(len(sc.vals))+" values and "+strconv.Itoa(sc.bytes)+" bytes, over "+strconv.Itoa(caps)+" values or "+strconv.Itoa(rn.r.ceil.ParentBytes)+" bytes (source.step_values_limit); take fewer values from the source, with a filter or a batch", nil)
				} else {
					sc.reason = reason
				}
				return false
			}
			sc.seen[key] = struct{}{}
			sc.vals = append(sc.vals, key)
			sc.bytes += len(key) + parentValueOverhead
			if track {
				sc.upOf[key] = ctxOf
			}
			rn.r.bud.notePeak(len(sc.vals))
			if need > 0 && len(sc.vals) >= need {
				sc.partial = true
				return false
			}
		}
		return true
	}
	if err := rn.eachRecordOf(ctx, parent, sc, need, caps, add); err != nil {
		return sc, err
	}
	return sc, sc.err
}

// tracksUp says whether a path reads the values of the steps two or more before (^.^.), which are then kept with each value.
func tracksUp(paths map[string]ingest.ValuePath) bool {
	for _, p := range paths {
		if p.Up > 1 {
			return true
		}
	}
	return false
}

// eachRecordOf gives the records of ds to add, with the map of the values they were asked with (nil for the first step). The first step is read
// through its pages; a step that has a parent is read once for each value of the parent, which is read first.
func (rn *run) eachRecordOf(ctx context.Context, ds ingest.Dataset, sc *scan, need, caps int, add func(it item, ctxOf map[string]any) bool) error {
	if ds.Parent == nil {
		rn.usePager(ds)
		rn.unit = nil
		return rn.walkParent(ctx, ds, sc, func(it item) bool { return add(it, nil) })
	}
	up, ok := rn.r.parentOf(ds)
	if !ok {
		return rn.fail(ingest.SrcInternal, "the parent of the dataset is not a dataset of the source", nil)
	}
	size, sep := rn.batchOf(ds)
	sub, err := rn.scanParent(ctx, ds, up, sep, need, min(caps, rn.r.ceil.ParentValues))
	if err != nil {
		return err
	}
	rn.noteUpstream(sc, ds, sub)
	if sub.reason != "" || sub.partial && len(sub.vals) == 0 {
		if sc.reason == "" {
			sc.reason = firstOf(sub.reason, "the step before gave no value, so the requests of "+ds.ID+" were not made")
		}
		return nil
	}
	names := sortedValueNames(ds)
	rn.inScan = true
	for _, chunk := range rn.chunks(ds, sub.vals, size) {
		u := &unit{names: names, rows: decodeRows(chunk), batch: ds.Parent.Batch != nil, sep: sep, seen: map[string]bool{}}
		if !u.batch {
			u.ctx = unitCtx(u, sub.upOf[chunk[0]])
		}
		rn.unit = u
		rn.usePager(ds)
		unitScan := &scan{seen: map[string]struct{}{}}
		err := rn.walkParent(ctx, ds, unitScan, func(it item) bool { return add(it, u.ctx) })
		switch {
		case err != nil:
			return err
		case unitScan.notFound && ds.OnNotFound == ingest.OnNotFoundSkip && !u.batch:
			sc.skipped++
			continue
		case unitScan.reason != "":
			sc.reason = unitScan.reason
			return nil
		}
		if unitScan.seenNote != "" {
			sc.notes = append(sc.notes, "the step "+stepName(ds)+" was read as what was seen: "+unitScan.seenNote)
		}
		if sc.err != nil || sc.partial || sc.reason != "" {
			break
		}
	}
	return nil
}

// noteUpstream takes what the step before did not read into what the dataset that reads it says of its own completeness: values passed over
// are what was not seen, and many of them make the read not complete (ADR-0117, for each step).
func (rn *run) noteUpstream(sc *scan, ds ingest.Dataset, sub *scan) {
	over := sub.invalid + sub.over
	total := sub.invalid + len(sub.vals) + sub.total
	sc.notes = append(sc.notes, sub.notes...)
	sc.over += over
	sc.total += total
	if sub.seenNote != "" {
		sc.notes = append(sc.notes, "the step before "+stepName(ds)+" was read as what was seen: "+sub.seenNote)
	}
	if over > 3 && over*20 > total && sc.reason == "" {
		sc.reason = strconv.Itoa(over) + " of " + strconv.Itoa(total) + " distinct values of a step before " + stepName(ds) + " were not read, which is more than 5% and more than 3, so the path or the rights may be wrong"
	}
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// stepName is the id of the step a hidden dataset reads, or the id of the dataset.
func stepName(ds ingest.Dataset) string {
	if i := strings.IndexByte(ds.ID, '.'); i >= 0 {
		return ds.ID[i+1:]
	}
	return ds.ID
}

// unitCtx is the map of the values a unit was asked with, and above them the map of the step before: what a path that begins with ^ reads.
func unitCtx(u *unit, up map[string]any) map[string]any {
	m := make(map[string]any, len(u.names)+1)
	for i, n := range u.names {
		if v := u.rows[0][i]; v.num {
			m[n] = json.Number(v.text)
		} else {
			m[n] = v.text
		}
	}
	if up != nil {
		m[ingest.UpKey] = up
	}
	return m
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

// usePager makes the pagination of the dataset the one the reads go by, with the most pages it allows.
func (rn *run) usePager(ds ingest.Dataset) {
	rn.pager = newPager(ds)
	rn.maxPages = orDefault(rn.pager.pg.MaxPages, ingest.DefaultMaxPages)
}

// chainTracksUp says whether the dataset, or a step before it, reads the values of the steps two or more before (^.^.).
func (rn *run) chainTracksUp(ds ingest.Dataset) bool {
	for d, depth := ds, 0; d.Parent != nil && depth < ingest.MaxSteps; depth++ {
		for _, text := range d.Parent.Values {
			if vp, err := ingest.ParseValuePath(text, true); err == nil && vp.Up > 1 {
				return true
			}
		}
		up, ok := rn.r.parentOf(d)
		if !ok {
			return false
		}
		d = up
	}
	return false
}

// requestVars are the names of the values the request of a step that has steps before it sends, or nil for a dataset that is not one of the
// steps (all of its values are sent).
func requestVars(ds ingest.Dataset) map[string]bool {
	if ds.Parent == nil || !strings.Contains(ds.Parent.Dataset, ".") || ds.Request == nil {
		return nil
	}
	out := map[string]bool{}
	add := func(s string) {
		names, _ := ingest.ParentVars(s)
		for _, n := range names {
			out[n] = true
		}
	}
	r := ds.Request
	add(r.Path)
	add(r.Follow)
	for _, v := range r.Query {
		add(v)
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			add(x)
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(r.Body)
	return out
}
