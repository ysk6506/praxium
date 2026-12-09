package ingest

import (
	"math"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The judging of the expectations (REQ-170): a judge counts the violations of the expectations of one dataset, or of one feed, over the rows it is shown a page at a
// time. What it holds does not grow with the rows, but for unique and references, which keep the values in a spool (an external sort, so that the memory is
// the size of a piece and the bytes are counted against the stage limit of the run).

// judgeEnv is what the judges of a receiving share: the place of the spools, the budget the spools write against, the plan, and the references that are
// judged when every dataset is in.
type judgeEnv struct {
	plan   *Plan
	files  *spoolHolder
	budget *stageBudget
	refs   *refChecks
	// judges are the judges of each dataset of the source (prepare).
	judges map[string]datasetJudges
	rows   int
	bytes  int
}

// spoolHolder makes the place of the spools of the judges when the first one needs it.
type spoolHolder struct {
	files SpoolFiles
	store SpoolStore
}

func (h *spoolHolder) get() (SpoolStore, error) {
	if h.store == nil {
		files := h.files
		if files == nil {
			files = new(MemorySpools).Files()
		}
		st, err := files()
		if err != nil {
			return nil, err
		}
		h.store = st
	}
	return h.store, nil
}

func (h *spoolHolder) close() {
	if h != nil && h.store != nil {
		h.store.Close()
	}
}

// judge counts the violations of the expectations of one dataset, or of one feed (feed is its id, empty for a dataset).
type judge struct {
	dataset string
	feed    string
	items   []Expectation
	at      []int // the index of the column of each expectation among the cells of a record, -1 for none
	allowed []map[string]bool
	types   []*model.ValueType // the value type of each matches_value_type expectation
	counts  []int
	records int
	// uniq is the spool of the values of each unique expectation and of each references expectation (its left side); nil for the others.
	uniq []*spool
	// lacking are the columns of the shape the dataset was seen to lack.
	lacking map[string]bool
}

// newJudge makes the judge of the expectations of a dataset (columns are its declared columns, in the order of its cells) or of a feed (feed is its id: it is shown
// the fields of rows by name). It is nil for no expectations, which the callers take as having none to judge.
func (env *judgeEnv) newJudge(dataset, feed string, list []Expectation, columns []string) (*judge, error) {
	if len(list) == 0 {
		return nil, nil
	}
	j := &judge{dataset: dataset, feed: feed, items: list, counts: make([]int, len(list)), uniq: make([]*spool, len(list)), lacking: map[string]bool{}}
	index := map[string]int{}
	for i, name := range columns {
		index[name] = i
	}
	for i, e := range list {
		at, ok := index[e.Column]
		if !ok {
			at = -1
		}
		j.at = append(j.at, at)
		set := map[string]bool(nil)
		if e.Kind == ExpectOneOf {
			set = map[string]bool{}
			for _, v := range e.Values {
				set[v] = true
			}
		}
		j.allowed = append(j.allowed, set)
		var vt *model.ValueType
		if e.Kind == ExpectValueType {
			vt = env.valueType(e.ValueType)
		}
		j.types = append(j.types, vt)
		if e.Kind == ExpectUnique || e.Kind == ExpectReferences {
			sp, err := env.newSpool()
			if err != nil {
				return nil, err
			}
			j.uniq[i] = sp
		}
	}
	return j, nil
}

func (env *judgeEnv) newSpool() (*spool, error) {
	store, err := env.files.get()
	if err != nil {
		return nil, err
	}
	sp := newSpool(store, env.rows, env.bytes)
	sp.onWrite = env.budget.addBytes
	return sp, nil
}

// valueType is the value type of the model that has the name, nil for none (the compilation has told the definition that names one that is not there).
func (env *judgeEnv) valueType(name string) *model.ValueType {
	for _, vt := range env.plan.reg.ValueTypes() {
		if vt.Name == name {
			return &vt
		}
	}
	return nil
}

// valueFits says whether a text is a value of the value type: a named type has its own rule (the address, the serial number), integer, number and boolean are the
// texts that read as one, and the other base kinds are any text.
func valueFits(vt *model.ValueType, text string) bool {
	text = strings.TrimSpace(text)
	if _, err := model.NormalizeValue(vt.ID, text); err != nil {
		return false
	}
	switch vt.Base {
	case model.BaseInteger:
		_, err := strconv.ParseInt(text, 10, 64)
		return err == nil
	case model.BaseNumber:
		f, err := strconv.ParseFloat(text, 64)
		return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case model.BaseBoolean:
		return text == "true" || text == "false"
	}
	return true
}

// cells judges a record by its cells, in the order of the columns the judge was made with.
func (j *judge) cells(cells []string) error {
	if j == nil {
		return nil
	}
	j.records++
	for i := range j.items {
		if at := j.at[i]; at >= 0 && at < len(cells) {
			if err := j.value(i, cells[at]); err != nil {
				return err
			}
		}
	}
	return nil
}

// fields judges a row by the names of its columns.
func (j *judge) fields(row map[string]string) error {
	if j == nil {
		return nil
	}
	j.records++
	for i, e := range j.items {
		if e.readsColumn() {
			if err := j.value(i, row[e.Column]); err != nil {
				return err
			}
		}
	}
	return nil
}

// missing notes the columns of the shape that a page of the dataset was seen to lack.
func (j *judge) missing(columns []string) {
	if j == nil {
		return
	}
	for _, c := range columns {
		j.lacking[c] = true
	}
}

// value judges one value against the expectation number i.
func (j *judge) value(i int, v string) error {
	if k := j.items[i].Kind; k == ExpectUnique || k == ExpectReferences {
		if trimmedEmpty(v) {
			return nil
		}
		return j.uniq[i].add(strings.TrimSpace(v), "", nil)
	}
	if j.violates(i, v) {
		j.counts[i]++
	}
	return nil
}

// violates says whether one value violates the expectation number i, for the kinds that are judged by a value alone: an empty value is for not_empty to judge.
func (j *judge) violates(i int, v string) bool {
	e := j.items[i]
	if e.Kind == ExpectNotEmpty {
		return trimmedEmpty(v)
	}
	if trimmedEmpty(v) {
		return false
	}
	switch e.Kind {
	case ExpectOneOf:
		return !j.allowed[i][v]
	case ExpectInRange:
		return !inRange(e, v)
	case ExpectValueType:
		return j.types[i] != nil && !valueFits(j.types[i], v)
	}
	return false
}

// inRange says whether the text is a number between the bounds of the expectation.
func inRange(e Expectation, v string) bool {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return false
	}
	return (e.From == nil || f >= *e.From) && (e.To == nil || f <= *e.To)
}

func trimmedEmpty(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
			return false
		}
	}
	return true
}

// violations is how many records violated the expectation number i once the rows are all seen: for the kinds of the number of records and of the shape the count
// is made here, for unique the spool is read, and a references expectation is judged when every dataset is in (refChecks).
func (j *judge) violations(i int) (int, error) {
	e := j.items[i]
	switch e.Kind {
	case ExpectMinRecords:
		return max(e.Min-j.records, 0), nil
	case ExpectMaxRecords:
		return max(j.records-e.Max, 0), nil
	case ExpectShape:
		n := 0
		for _, c := range e.Values {
			if j.lacking[c] {
				n++
			}
		}
		return n, nil
	case ExpectUnique:
		return j.duplicates(i)
	}
	return j.counts[i], nil
}

// duplicates counts the records of a unique expectation that repeat a value, reading the spool in order.
func (j *judge) duplicates(i int) (int, error) {
	sp := j.uniq[i]
	defer sp.remove()
	src, err := sp.open()
	if err != nil {
		return 0, err
	}
	defer src.close()
	n, prev, have := 0, "", false
	for {
		rec, ok, err := src.next()
		if err != nil {
			return 0, err
		}
		if !ok {
			return n, nil
		}
		if have && rec.sort == prev {
			n++
		}
		prev, have = rec.sort, true
	}
}

// done is called when the dataset (or the rows of the feed) are all seen: it adds the violations of the warning expectations to the problems of the dataset line,
// and says the first failing expectation that was violated. A references expectation is left to refChecks.
func (j *judge) done(line *DatasetIntake) error {
	if j == nil {
		return nil
	}
	var failed *ExpectationError
	for i, e := range j.items {
		if e.Kind == ExpectReferences {
			continue
		}
		n, err := j.violations(i)
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		failed = j.report(line, e, n, failed)
	}
	if failed != nil {
		return failed
	}
	return nil
}

// report adds the violations of a warning expectation to the problems of the line and, for a failing one, gives the error of the first of them.
func (j *judge) report(line *DatasetIntake, e Expectation, n int, failed *ExpectationError) *ExpectationError {
	if e.Fails() {
		if failed == nil {
			return &ExpectationError{Dataset: j.dataset, Feed: j.feed, Kind: e.Kind, Violations: n}
		}
		return failed
	}
	if line.Problems == nil {
		line.Problems = map[string]int{}
	}
	line.Problems[e.ProblemKind()] += n
	return failed
}
