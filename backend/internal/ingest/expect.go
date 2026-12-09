package ingest

import (
	"strconv"
)

// The expectations of a dataset (REQ-170): a fixed set of kinds, written in the definition of the dataset, that the receiving judges the
// records of a run by. A violation is a warning, counted in the problems of the run's report, or a failure, which stops the run before it
// computes anything: the run ends as canceled with the reason expectation_failed and what it staged is emptied, as for stage_limit. No
// expectation holds a value of the source in its answer; the counts and the names of the definition are all it says.

// The kinds of an expectation.
const (
	// ExpectNotEmpty: the column has a value (not empty after trimming) in every record of the run.
	ExpectNotEmpty = "not_empty"
	// ExpectOneOf: the value of the column is one of Values in every record that has one (an empty value is for not_empty to judge).
	ExpectOneOf = "one_of"
	// ExpectMinRecords: the dataset gives at least Min records in the run (a dataset that is read whole; a seen-only read is judged as well).
	ExpectMinRecords = "min_records"
)

// What a violation of an expectation does.
const (
	ExpectWarn = "warn"
	ExpectFail = "fail"
)

// The limits of the expectations of one dataset.
const (
	MaxExpectations      = 16
	MaxExpectationValues = 64
	MaxExpectationValue  = 200
)

// GuardExpectation is the reason of a run that a failing expectation stopped (REQ-170). It is found while receiving and always stops the
// run, so it is not one of GuardCodes: accepting it would let nothing go on. The way on is the source, or the expectation.
const GuardExpectation = "expectation_failed"

// ProblemExpectationPrefix begins the kind under which a warning expectation counts its violations in the problems of a dataset.
const ProblemExpectationPrefix = "expectation_"

// Expectation is one expectation of a dataset.
type Expectation struct {
	Kind        string   `json:"kind"`
	Column      string   `json:"column,omitempty"`
	Values      []string `json:"values,omitempty"`
	Min         int      `json:"min,omitempty"`
	OnViolation string   `json:"on_violation,omitempty"`
}

// Fails says that a violation stops the run: the default is to warn.
func (e Expectation) Fails() bool { return e.OnViolation == ExpectFail }

// ProblemKind is the kind under which the violations of a warning expectation are counted.
func (e Expectation) ProblemKind() string { return ProblemExpectationPrefix + e.Kind }

// checkExpectations says what is wrong with the expectations of a dataset, as definition.wrong_kind of the field.
func (d Dataset) checkExpectations(c *collector, source, at string) {
	if len(d.Expectations) == 0 {
		return
	}
	declared := map[string]bool{}
	for _, col := range d.Columns {
		declared[col.Name] = true
	}
	wrong := func(i int, field, wanted, given string) {
		c.add(ecDefWrongKind, at+ptr("expectations", i, field), Params{"field": "expectations." + field, "wanted": wanted, "given": clip(given, idClipAt), "line": 0},
			"source %s, dataset %s: expectation %d: %s is %s", source, d.ID, i, field, wanted)
	}
	if len(d.Expectations) > MaxExpectations {
		wrong(MaxExpectations, "kind", "at most "+strconv.Itoa(MaxExpectations)+" expectations", strconv.Itoa(len(d.Expectations)))
		return
	}
	for i, e := range d.Expectations {
		e.check(i, declared, wrong)
	}
}

// check says what is wrong with one expectation, through wrong (the place in the list, the field, what it wants and what it was given).
func (e Expectation) check(i int, declared map[string]bool, wrong func(i int, field, wanted, given string)) {
	switch e.Kind {
	case ExpectNotEmpty, ExpectOneOf, ExpectMinRecords:
	default:
		wrong(i, "kind", "one of not_empty, one_of and min_records", e.Kind)
		return
	}
	if e.OnViolation != "" && e.OnViolation != ExpectWarn && e.OnViolation != ExpectFail {
		wrong(i, "on_violation", "warn or fail", e.OnViolation)
	}
	if e.Kind == ExpectMinRecords {
		if e.Min < 1 || e.Column != "" || len(e.Values) > 0 {
			wrong(i, "min", "a number from 1, with no column and no values", strconv.Itoa(e.Min))
		}
		return
	}
	if !declared[e.Column] {
		wrong(i, "column", "a column the dataset declares", e.Column)
	}
	if e.Min != 0 {
		wrong(i, "min", "only for min_records", strconv.Itoa(e.Min))
	}
	e.checkValues(i, wrong)
}

// checkValues says what is wrong with the values of an expectation of a column: one_of needs some, and not_empty has none.
func (e Expectation) checkValues(i int, wrong func(i int, field, wanted, given string)) {
	n := len(e.Values)
	switch {
	case e.Kind == ExpectNotEmpty && n > 0:
		wrong(i, "values", "only for one_of", strconv.Itoa(n))
	case e.Kind == ExpectOneOf && (n < 1 || n > MaxExpectationValues):
		wrong(i, "values", "from 1 to "+strconv.Itoa(MaxExpectationValues)+" values", strconv.Itoa(n))
	}
	for _, v := range e.Values {
		if len(v) > MaxExpectationValue {
			wrong(i, "values", "values of at most "+strconv.Itoa(MaxExpectationValue)+" bytes", strconv.Itoa(len(v)))
			return
		}
	}
}

// ExpectationError says that a failing expectation was violated while a dataset was received. The runner ends the run as canceled with
// the reason expectation_failed.
type ExpectationError struct {
	Dataset, Kind string
	Violations    int
}

func (e *ExpectationError) Error() string {
	return "dataset " + e.Dataset + ": " + strconv.Itoa(e.Violations) + " violations of its expectation " + e.Kind + ", which fails the run"
}

// Reason is the reason of the safeguards that the run is ended with.
func (e *ExpectationError) Reason() GuardReason {
	return GuardReason{Code: GuardExpectation, Dataset: e.Dataset, Expectation: e.Kind, Violations: e.Violations, Stop: true}
}

// judge counts the violations of the expectations of one dataset over its pages.
type judge struct {
	items   []Expectation
	columns []int // the index of the column of each expectation, -1 for none
	allowed []map[string]bool
	counts  []int
	records int
}

func newJudge(ds Dataset) *judge {
	if len(ds.Expectations) == 0 {
		return nil
	}
	j := &judge{items: ds.Expectations}
	index := map[string]int{}
	for i, col := range ds.Columns {
		index[col.Name] = i
	}
	for _, e := range ds.Expectations {
		at, ok := index[e.Column]
		if !ok {
			at = -1
		}
		j.columns = append(j.columns, at)
		var set map[string]bool
		if e.Kind == ExpectOneOf {
			set = map[string]bool{}
			for _, v := range e.Values {
				set[v] = true
			}
		}
		j.allowed = append(j.allowed, set)
	}
	j.counts = make([]int, len(ds.Expectations))
	return j
}

// page counts the violations of the records of a page. A record that a rule filtered out is judged as well: it was received.
func (j *judge) page(sp StagePage) {
	if j == nil {
		return
	}
	j.records += len(sp.Records)
	for _, rec := range sp.Records {
		for i, e := range j.items {
			at := j.columns[i]
			if at < 0 || at >= len(rec.Fields) {
				continue
			}
			v := rec.Fields[at]
			switch e.Kind {
			case ExpectNotEmpty:
				if trimmedEmpty(v) {
					j.counts[i]++
				}
			case ExpectOneOf:
				if !trimmedEmpty(v) && !j.allowed[i][v] {
					j.counts[i]++
				}
			}
		}
	}
}

func trimmedEmpty(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
			return false
		}
	}
	return true
}

// done is called when the dataset is received whole: it judges min_records, adds the violations of the warning expectations to the problems
// of the dataset line, and says the first failing expectation that was violated.
func (j *judge) done(line *DatasetIntake) error {
	if j == nil {
		return nil
	}
	var failed *ExpectationError
	for i, e := range j.items {
		n := j.counts[i]
		if e.Kind == ExpectMinRecords && j.records < e.Min {
			n = e.Min - j.records
		}
		if n == 0 {
			continue
		}
		if e.Fails() {
			if failed == nil {
				failed = &ExpectationError{Dataset: line.Dataset, Kind: e.Kind, Violations: n}
			}
			continue
		}
		if line.Problems == nil {
			line.Problems = map[string]int{}
		}
		line.Problems[e.ProblemKind()] += n
	}
	if failed != nil {
		return failed
	}
	return nil
}
