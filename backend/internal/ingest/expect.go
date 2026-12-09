package ingest

import (
	"slices"
	"strconv"
	"strings"
)

// The expectations of a dataset and of a feed (REQ-170): a fixed set of kinds, written in the definition of the dataset or of the feed, that the receiving
// judges the records of a run by. The expectations of a dataset judge the records as the source gives them (a record a rule filtered out as well: it was received),
// those of a feed the rows the feed reads, after the refinements (judge.go, expect_feed.go). A violation is a warning, counted in the problems of the run's report, or a failure, which stops the run before it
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
	// ExpectMaxRecords: the dataset gives at most Max records in the run.
	ExpectMaxRecords = "max_records"
	// ExpectInRange: the value of the column is a number from From to To (either may be left out) in every record that has one.
	ExpectInRange = "in_range"
	// ExpectValueType: the value of the column is a value of the value type ValueType of the model in every record that has one.
	ExpectValueType = "matches_value_type"
	// ExpectUnique: no two records have the same value of the column (an empty value is for not_empty to judge). The violations are the records after the first of each value.
	ExpectUnique = "unique"
	// ExpectReferences: the value of the column is a value of the column of another dataset of the source that is received in the same run. The violations are the records whose value that dataset does not have.
	ExpectReferences = "references"
	// ExpectShape: the dataset has the columns that Values name (a dataset of a file that lacks one of them); the violations are the columns it lacks. Only a dataset has it.
	ExpectShape = "shape"
)

// expectKinds is the kinds in the order the definition names them, with the fields each reads besides kind and on_violation.
var expectKinds = []struct {
	kind   string
	fields []string
}{
	{ExpectNotEmpty, []string{"column"}}, {ExpectOneOf, []string{"column", "values"}}, {ExpectMinRecords, []string{"min"}}, {ExpectMaxRecords, []string{"max"}},
	{ExpectInRange, []string{"column", "from", "to"}}, {ExpectValueType, []string{"column", "value_type"}}, {ExpectUnique, []string{"column"}},
	{ExpectReferences, []string{"column", "references"}}, {ExpectShape, []string{"values"}},
}

// What a violation of an expectation does.
const (
	ExpectWarn = "warn"
	ExpectFail = "fail"
)

// The limits of the expectations of one dataset or feed.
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

// Expectation is one expectation of a dataset or of a feed.
type Expectation struct {
	Kind   string   `json:"kind"`
	Column string   `json:"column,omitempty"`
	Values []string `json:"values,omitempty"`
	Min    int      `json:"min,omitempty"`
	Max    int      `json:"max,omitempty"`
	// From and To are the bounds of in_range; ValueType is the name of the value type of matches_value_type; References is the column of another dataset that
	// the values of the column are in.
	From        *float64   `json:"from,omitempty"`
	To          *float64   `json:"to,omitempty"`
	ValueType   string     `json:"value_type,omitempty"`
	References  *ExpectRef `json:"references,omitempty"`
	OnViolation string     `json:"on_violation,omitempty"`
}

// ExpectRef is a column of a dataset of the source.
type ExpectRef struct {
	Dataset string `json:"dataset"`
	Column  string `json:"column"`
}

// expectFieldOrder is the fields of an expectation besides kind and on_violation, in the order they are checked.
var expectFieldOrder = []string{"column", "values", "min", "max", "from", "to", "value_type", "references"}

// present says which of the fields of the expectation are written, by their names in the definition.
func (e Expectation) present() map[string]bool {
	return map[string]bool{"column": e.Column != "", "values": len(e.Values) > 0, "min": e.Min != 0, "max": e.Max != 0, "from": e.From != nil, "to": e.To != nil,
		"value_type": e.ValueType != "", "references": e.References != nil}
}

// readsColumn says that the expectation is about the values of one column.
func (e Expectation) readsColumn() bool { return slices.Contains(expectKindFields(e.Kind), "column") }

// expectKindFields is the fields the kind reads, nil for a kind that is none.
func expectKindFields(kind string) []string {
	for _, k := range expectKinds {
		if k.kind == kind {
			return k.fields
		}
	}
	return nil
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
	CheckExpectations(d.Expectations, declared, false, wrong)
}

// CheckExpectations says what is wrong with the expectations of a dataset or (feed true) of a feed, through wrong (the place in the list, the field, what it wants and
// what it was given); declared are the columns the expectations may read.
func CheckExpectations(list []Expectation, declared map[string]bool, feed bool, wrong func(i int, field, wanted, given string)) {
	if len(list) > MaxExpectations {
		wrong(MaxExpectations, "kind", "at most "+strconv.Itoa(MaxExpectations)+" expectations", strconv.Itoa(len(list)))
		return
	}
	for i, e := range list {
		e.check(i, declared, feed, wrong)
	}
}

// check says what is wrong with one expectation: its kind, the fields the kind does not read, and what the kind needs of the fields it reads.
func (e Expectation) check(i int, declared map[string]bool, feed bool, wrong func(i int, field, wanted, given string)) {
	fields := expectKindFields(e.Kind)
	if fields == nil || (feed && e.Kind == ExpectShape) {
		wrong(i, "kind", "one of "+strings.Join(expectKindNames(feed), ", "), e.Kind)
		return
	}
	if e.OnViolation != "" && e.OnViolation != ExpectWarn && e.OnViolation != ExpectFail {
		wrong(i, "on_violation", "warn or fail", e.OnViolation)
	}
	there := e.present()
	for _, field := range expectFieldOrder {
		if there[field] && !slices.Contains(fields, field) {
			wrong(i, field, "not read by "+e.Kind+": it reads "+strings.Join(fields, ", "), "")
		}
	}
	if e.readsColumn() && !declared[e.Column] {
		wrong(i, "column", "a column the "+map[bool]string{false: "dataset declares", true: "feed reads"}[feed], e.Column)
	}
	e.checkNeeds(i, wrong)
}

// expectKindNames is the names of the kinds a dataset (or, feed true, a feed) may have.
func expectKindNames(feed bool) []string {
	names := make([]string, 0, len(expectKinds))
	for _, k := range expectKinds {
		if !feed || k.kind != ExpectShape {
			names = append(names, k.kind)
		}
	}
	return names
}

// checkNeeds says what the kind needs of the fields it reads.
func (e Expectation) checkNeeds(i int, wrong func(i int, field, wanted, given string)) {
	switch e.Kind {
	case ExpectMinRecords, ExpectMaxRecords:
		e.checkCount(i, wrong)
	case ExpectInRange:
		if (e.From == nil && e.To == nil) || (e.From != nil && e.To != nil && *e.From > *e.To) {
			wrong(i, "from", "a bound or two, from not above to", "")
		}
	case ExpectValueType, ExpectReferences:
		e.checkTarget(i, wrong)
	case ExpectOneOf, ExpectShape:
		e.checkValues(i, wrong)
	}
}

// checkCount says what is wrong with the number of min_records or max_records.
func (e Expectation) checkCount(i int, wrong func(i int, field, wanted, given string)) {
	field, n := "min", e.Min
	if e.Kind == ExpectMaxRecords {
		field, n = "max", e.Max
	}
	if n < 1 {
		wrong(i, field, "a number from 1", strconv.Itoa(n))
	}
}

// checkTarget says what is wrong with what matches_value_type or references names.
func (e Expectation) checkTarget(i int, wrong func(i int, field, wanted, given string)) {
	if e.Kind == ExpectValueType && e.ValueType == "" {
		wrong(i, "value_type", "the name of a value type of the model", "")
	}
	if e.Kind == ExpectReferences && (e.References == nil || e.References.Dataset == "" || e.References.Column == "") {
		wrong(i, "references", "a dataset and a column of it", "")
	}
}

// checkValues says what is wrong with the values of an expectation: one_of and shape need some, not too many, none too long.
func (e Expectation) checkValues(i int, wrong func(i int, field, wanted, given string)) {
	if n := len(e.Values); n < 1 || n > MaxExpectationValues {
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
	// Feed is the feed whose expectation it was, empty for the expectation of a dataset.
	Feed       string
	Violations int
}

func (e *ExpectationError) Error() string {
	if e.Feed != "" {
		return "feed " + e.Feed + " of dataset " + e.Dataset + ": " + strconv.Itoa(e.Violations) + " violations of its expectation " + e.Kind + ", which fails the run"
	}
	return "dataset " + e.Dataset + ": " + strconv.Itoa(e.Violations) + " violations of its expectation " + e.Kind + ", which fails the run"
}

// Reason is the reason of the safeguards that the run is ended with.
func (e *ExpectationError) Reason() GuardReason {
	return GuardReason{Code: GuardExpectation, Dataset: e.Dataset, Feed: e.Feed, Expectation: e.Kind, Violations: e.Violations, Stop: true}
}
