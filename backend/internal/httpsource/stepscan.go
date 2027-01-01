package httpsource

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// maxValuesOfRecord is the most values one record of the step before may give (ADR-0239).
const maxValuesOfRecord = 1000

// tupleColumns is the values of each name in a record of the parent. A path that finds nothing is one value that is not ok, except a path
// with [*], which gives none. tooMany is true when the tuples would be more than a record may give.
func tupleColumns(names []string, paths map[string]ingest.ValuePath, rec, outer any) (cols [][]typedVal, total int, tooMany bool) {
	cols = make([][]typedVal, len(names))
	total = 1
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
	return cols, total, false
}

// tupleKey joins the values of one tuple with their kinds (a text or an integer), or says why one of them is not sent (the reason is
// a fixed text of what is wrong with a value; it never has the value).
func tupleKey(names []string, cols [][]typedVal, idx []int, check func(name string, v typedVal) string) (key, why string) {
	tuple := make([]string, len(names))
	for i := range names {
		v := cols[i][idx[i]]
		if !v.ok {
			return "", firstOf(v.why, whyNoValue)
		}
		if why := check(names[i], v); why != "" {
			return "", why
		}
		kind := "s"
		if v.num {
			kind = "i"
		}
		tuple[i] = kind + v.text
	}
	return strings.Join(tuple, "\x1f"), ""
}

// tupleKeys is the values of a record of the parent, each tuple with its kinds joined; a path with [*] gives several tuples. invalid is
// how many tuples had a value that is not sent, and why says what was wrong with the first of them. A record with a path that finds nothing
// is one invalid tuple, except where the path has [*] and the array has no element, which gives no tuple.
func tupleKeys(names []string, paths map[string]ingest.ValuePath, rec, outer any, check func(name string, v typedVal) string) (keys []string, invalid int, whys whyCount, many bool) {
	cols, total, tooMany := tupleColumns(names, paths, rec, outer)
	if tooMany || total == 0 {
		return nil, 0, nil, tooMany
	}
	idx := make([]int, len(names))
	for n := 0; n < total; n++ {
		if key, w := tupleKey(names, cols, idx, check); w == "" {
			keys = append(keys, key)
		} else {
			invalid++
			whys = whys.add(w, 1)
		}
		for i := len(idx) - 1; i >= 0; i-- { // the next tuple
			if idx[i]++; idx[i] < len(cols[i]) {
				break
			}
			idx[i] = 0
		}
	}
	return keys, invalid, whys, false
}

// scanState is what the reading of one parent keeps while its records come.
type scanState struct {
	rn      *run
	paths   map[string]ingest.ValuePath
	names   []string
	sc      *scan
	check   func(name string, v typedVal) string
	need    int
	caps    int
	track   bool
	stepErr bool
}

// add takes the values of one record of the parent into the scan, and says whether the records go on.
func (st *scanState) add(it item, ctxOf map[string]any) bool {
	rn, sc := st.rn, st.sc
	rec := rn.cleanValue(it.rec)
	if it.expanded && it.elem == 0 {
		rn.cleanValue(it.outer)
	}
	var outer any = ctxOf
	if it.expanded {
		outer = it.outer
	}
	keys, invalid, whys, many := tupleKeys(st.names, st.paths, rec, outer, st.check)
	if many {
		sc.err = rn.fail(ingest.SrcResponseFormat, "a record of the step gave more than "+strconv.Itoa(maxValuesOfRecord)+" values (source.step_values_limit)", nil)
		return false
	}
	sc.invalid += invalid
	sc.whys = sc.whys.merge(whys)
	sc.why = firstOf(sc.why, whys.first())
	for _, key := range keys {
		if _, dup := sc.seen[key]; dup {
			continue
		}
		if !st.keep(key, ctxOf) {
			return false
		}
	}
	return true
}

// keep puts one new value into the scan. It says false when the scan ends: the values are as many as a check needs, or more than a step
// may hold.
func (st *scanState) keep(key string, ctxOf map[string]any) bool {
	rn, sc := st.rn, st.sc
	if st.need == 0 && (len(sc.vals) >= st.caps || sc.bytes+len(key)+parentValueOverhead > rn.r.ceil.ParentBytes) {
		st.tooMany()
		return false
	}
	sc.seen[key] = struct{}{}
	sc.vals = append(sc.vals, key)
	sc.bytes += len(key) + parentValueOverhead
	if st.track {
		sc.upOf[key] = ctxOf
	}
	rn.r.bud.notePeak(len(sc.vals))
	if st.need > 0 && len(sc.vals) >= st.need {
		sc.partial = true
		return false
	}
	return true
}

// tooMany says that the values are more than the limits: an error for a step of a line, and a reason (a dataset that is not complete) for a
// parent of a dataset.
func (st *scanState) tooMany() {
	rn, sc := st.rn, st.sc
	if st.stepErr {
		sc.err = rn.fail(ingest.SrcResponseFormat, "the values of the step are more than a step may hold: "+strconv.Itoa(len(sc.vals))+" values and "+strconv.Itoa(sc.bytes)+" bytes, over "+strconv.Itoa(st.caps)+" values or "+strconv.Itoa(rn.r.ceil.ParentBytes)+" bytes (source.step_values_limit); take fewer values from the source, with a filter or a batch", nil)
		return
	}
	sc.reason = "the parent has more distinct values than " + strconv.Itoa(st.caps) + " (parent.max_requests times the size of a batch, at most " + strconv.Itoa(rn.r.ceil.ParentValues) + ") or more than " + strconv.Itoa(rn.r.ceil.ParentBytes) + " bytes of them, so no request of the dataset was made"
}

// valueCheck says why a value of the parent may not be sent by the request of ds, or "" when it may: a follow value is a link of the same
// server, a value that the request does not send is only carried to a later step, and any other is a text that is one step of a path or a query.
func (rn *run) valueCheck(ds ingest.Dataset, sep string) func(name string, v typedVal) string {
	followName := ""
	if ds.Request != nil {
		followName = followVar(ds.Request.Follow)
	}
	sent := requestVars(ds)
	return func(name string, v typedVal) string {
		switch {
		case name == followName:
			if v.num {
				return "a link to follow is a text, and the value is a number"
			}
			_, reason := rn.followURL(v.text)
			return reason
		case sent != nil && !sent[name]:
			if len(v.text) > maxFollowBytes { // carried to a step after this one, and never sent
				return "a value is longer than 8 KiB"
			}
			return ""
		}
		return whyNotSent(v.text, sep)
	}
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
	saved, savedMax, savedUnit, savedScan := rn.pager, rn.maxPages, rn.unit, rn.inScan
	defer func() { rn.pager, rn.maxPages, rn.unit, rn.inScan = saved, savedMax, savedUnit, savedScan }()
	rn.unit = nil
	st := &scanState{rn: rn, paths: paths, names: sortedValueNames(ds), need: need, caps: caps,
		sc: &scan{seen: map[string]struct{}{}}, check: rn.valueCheck(ds, sep),
		track: rn.trackUp || tracksUp(paths), stepErr: strings.Contains(ds.Parent.Dataset, ".")}
	if st.track {
		st.sc.upOf = map[string]map[string]any{}
	}
	if err := rn.eachRecordOf(ctx, parent, st.sc, need, caps, st.add); err != nil {
		return st.sc, err
	}
	return st.sc, st.sc.err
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
	rn.inScan = true
	return rn.eachUnitOf(ctx, ds, sc, sub, rn.chunks(ds, sub.vals, size), add)
}

// eachUnitOf reads a step for all the values of the step before. What the step itself did not see goes into the notes of the scan as it does for the step
// of a dataset: a value of a batch with no record, and answers that are all without a record for more than three values (ADR-0117, for each step).
func (rn *run) eachUnitOf(ctx context.Context, ds ingest.Dataset, sc, sub *scan, chunks [][]string, add func(it item, ctxOf map[string]any) bool) error {
	k, records := newKid(ds), 0
	counted := func(it item, ctxOf map[string]any) bool {
		records++
		k.matched(it)
		return add(it, ctxOf)
	}
	for _, chunk := range chunks {
		k.u = rn.stepUnit(ds, chunk, sub)
		if stop, err := rn.eachUnit(ctx, ds, sc, k.u, counted); err != nil || stop {
			return err // a unit that was cut is not judged: its other values may be in what was not read
		}
		k.unitEnded()
	}
	if k.unmatched > 0 {
		sc.notes = append(sc.notes, strconv.Itoa(k.unmatched)+" values of a batch of the step "+stepName(ds)+" had no record in the answer, so what they have was not seen")
	}
	if values := sub.missed() + len(sub.vals); values > 3 && records == 0 {
		sc.notes = append(sc.notes, "the answers of the step "+stepName(ds)+" to all "+strconv.Itoa(len(sub.vals))+" values were empty: check the rights or the path of the request")
	}
	return nil
}

// stepUnit is the unit of one chunk of the values of the step before.
func (rn *run) stepUnit(ds ingest.Dataset, chunk []string, sub *scan) *unit {
	_, sep := rn.batchOf(ds)
	u := &unit{names: sortedValueNames(ds), rows: decodeRows(chunk), batch: ds.Parent.Batch != nil, sep: sep, seen: map[string]bool{}}
	if !u.batch {
		u.ctx = unitCtx(u, sub.upOf[chunk[0]])
	}
	return u
}

// eachUnit reads ds for one unit, and gives its records to add. It says true when the records stop.
func (rn *run) eachUnit(ctx context.Context, ds ingest.Dataset, sc *scan, u *unit, add func(it item, ctxOf map[string]any) bool) (bool, error) {
	rn.unit = u
	rn.usePager(ds)
	unitScan := &scan{seen: map[string]struct{}{}}
	err := rn.walkParent(ctx, ds, unitScan, func(it item) bool { return add(it, u.ctx) })
	switch {
	case err != nil:
		return true, err
	case unitScan.notFound && ds.OnNotFound == ingest.OnNotFoundSkip && !u.batch:
		sc.skipped++
		return false, nil
	case unitScan.reason != "":
		sc.reason = unitScan.reason
		return true, nil
	}
	if unitScan.seenNote != "" {
		sc.notes = append(sc.notes, "the step "+stepName(ds)+" was read as what was seen: "+unitScan.seenNote)
	}
	return sc.err != nil || sc.partial || sc.reason != "", nil
}

// noteUpstream takes what the step before did not read into what the dataset that reads it says of its own completeness: values passed over
// are what was not seen, and many of them make the read not complete (ADR-0117, for each step).
func (rn *run) noteUpstream(sc *scan, ds ingest.Dataset, sub *scan) {
	over := sub.missed() + sub.over
	total := sub.missed() + len(sub.vals) + sub.total
	sc.notes = append(sc.notes, sub.notes...)
	sc.over += over
	sc.total += total
	sc.whys = sc.whys.merge(sub.whys)
	sc.why = firstOf(sc.why, sub.why)
	if sub.seenNote != "" {
		sc.notes = append(sc.notes, "the step before "+stepName(ds)+" was read as what was seen: "+sub.seenNote)
	}
	if over > 3 && over*20 > total && sc.reason == "" {
		sc.reason = strconv.Itoa(over) + " of " + strconv.Itoa(total) + " distinct values of a step before " + stepName(ds) + " were not read, which is more than 5% and more than 3, so the path or the rights may be wrong" + whyNote(sub.why)
	}
}

// whyNote is the sentence that says what was wrong with the first value that was not sent, or nothing.
func whyNote(why string) string {
	if why == "" {
		return ""
	}
	return " (the first value that was not sent: " + why + ")"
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
	r := ds.Request
	addVars(out, r.Path)
	addVars(out, r.Follow)
	for _, v := range r.Query {
		addVars(out, v)
	}
	walkVars(out, r.Body)
	return out
}

func addVars(out map[string]bool, s string) {
	names, _ := ingest.ParentVars(s)
	for _, n := range names {
		out[n] = true
	}
}

// walkVars adds the names of the values in the strings of a body.
func walkVars(out map[string]bool, v any) {
	switch x := v.(type) {
	case string:
		addVars(out, x)
	case map[string]any:
		for _, e := range x {
			walkVars(out, e)
		}
	case []any:
		for _, e := range x {
			walkVars(out, e)
		}
	}
}

// whyCount is how many values were not sent for each reason (a fixed text of what is wrong with a value, never the value), in the order the reasons were
// first met.
type whyCount []ingest.NotSent

func (w whyCount) add(why string, n int) whyCount {
	for i := range w {
		if w[i].Reason == why {
			w[i].Count += n
			return w
		}
	}
	return append(w, ingest.NotSent{Reason: why, Count: n})
}

func (w whyCount) merge(other whyCount) whyCount {
	for _, o := range other {
		w = w.add(o.Reason, o.Count)
	}
	return w
}

// first is the reason met first, or nothing.
func (w whyCount) first() string {
	if len(w) == 0 {
		return ""
	}
	return w[0].Reason
}
