package ingest

import (
	"reflect"
	"slices"
	"sort"
	"strings"
)

// The steps of a read (ADR-0239): a line of requests, each of which takes values from the records of the one before. A dataset has its own
// steps (steps), or it takes its records from a step of a read the source names (read, step, expand) that other datasets use too. The
// reader does not read steps itself: ExpandSteps turns them into datasets of the form the parent and child datasets of ADR-0111 have, a
// hidden dataset for each step before the one the dataset reads, and the reader reads those.

// The most steps of a read, and the most names of values a step takes.
const (
	MaxSteps      = 5
	MaxFromValues = 16
)

// Step is one request of a read and what is read of its answer.
type Step struct {
	// ID names the step in the dataset or the read; a lower-case letter, then lower-case letters, digits and "_" (at most 32).
	ID string `json:"id"`
	// Request is the request of the step: a path, or a follow, with the query and the body.
	Request *Request `json:"request"`
	// From says which values this step takes from the records of the step before it, and how they go in a request. The first step has none.
	From *From `json:"from,omitempty"`
	// Items is where the records are in the answer (records_path of a dataset).
	Items string `json:"items,omitempty"`
	// Pagination, ResponseFormat, MissingArray and MaxElements are the same as those of a dataset.
	Pagination     *Pagination `json:"pagination,omitempty"`
	ResponseFormat string      `json:"response_format,omitempty"`
	MissingArray   string      `json:"missing_array,omitempty"`
	MaxElements    int         `json:"max_elements,omitempty"`
}

// From is how a step takes values of the step before: Values says, for each name, the path of the value in a record of that step, and
// Batch puts several values in one request.
type From struct {
	Values map[string]string `json:"values"`
	Batch  *Batch            `json:"batch,omitempty"`
	// Transform passes the value of a name of Values through the operations of a column's transform (ADR-0251) before a request uses it.
	Transform map[string][]TransformStep `json:"transform,omitempty"`
}

// Read is a line of steps that a source names, so that several datasets read their records from it with the requests made once.
type Read struct {
	ID    string `json:"id"`
	Steps []Step `json:"steps"`
	// MaxRequests and MaxSeconds are the most requests, and the longest time, one read of the steps may take, all steps together.
	MaxRequests int `json:"max_requests,omitempty"`
	MaxSeconds  int `json:"max_seconds,omitempty"`
	// PostReads says that a POST among the steps only reads, as the field of a dataset does.
	PostReads bool `json:"post_reads,omitempty"`
}

// UsesSteps says that the dataset is read from steps, its own or those of a read of the source.
func (d Dataset) UsesSteps() bool { return len(d.Steps) > 0 || d.Read != "" }

// StepID is the id of the hidden dataset that reads a step of a dataset.
func StepID(dataset, step string) string { return dataset + "." + step }

func (s Source) readByID(id string) (Read, bool) {
	for _, r := range s.Reads {
		if r.ID == id {
			return r, true
		}
	}
	return Read{}, false
}

// stepProblem is a thing wrong in the steps of a dataset: where it is, which code and why.
type stepProblem struct {
	code   *errCode
	at     []any
	field  string
	reason string
}

// ExpandSteps gives the dataset in the form the reader reads (the request, the records_path, the pagination and the parent of the step
// it reads) and the hidden datasets of the steps before it, from the first. A dataset that uses no steps is returned as it is. The
// problems are what is wrong in the definition; the datasets are given as far as they go.
func (s Source) ExpandSteps(d Dataset) (Dataset, []Dataset, []stepProblem) {
	if !d.UsesSteps() {
		return d, nil, nil
	}
	line, probs := s.stepsOf(d)
	steps, upto := line.steps, line.upto
	if upto < 0 {
		return d, nil, probs
	}
	if d.Read == "" { // the steps of a read are checked once, where the read is written (checkReads), not for each dataset that reads it
		probs = append(probs, checkStepList(steps, d)...)
	}
	// A POST among the steps only reads where the dataset or the read it reads says post_reads: each step is read as a dataset that says it.
	d.PostReads = line.post
	helpers := make([]Dataset, upto)
	for k := 0; k < upto; k++ {
		helpers[k] = hiddenStep(d, steps[k], steps, k)
	}
	leaf := d
	st := steps[upto]
	leaf.Request, leaf.Pagination, leaf.RecordsPath = st.Request, st.Pagination, st.Items
	leaf.Steps, leaf.Read, leaf.Step = nil, "", ""
	leaf = leaf.withStepFields(st)
	if d.Expand != "" {
		if st.Items == "" {
			probs = append(probs, stepProblem{code: ecAdStepsInvalid, at: []any{"expand"}, field: "expand", reason: "needs items on the step, the array whose records have the array to open"})
		} else {
			leaf.RecordsPath = st.Items + "[*]." + d.Expand
		}
		leaf.MissingArray, leaf.MaxElements = d.MissingArray, d.MaxElements
	}
	leaf.Expand = ""
	if upto > 0 {
		leaf.Parent = stepParent(d, steps, upto)
		leaf.Parent.MaxRequests, leaf.Parent.MaxSeconds = line.maxReq, line.maxSec
	}
	if st.Request != nil {
		leaf.OnNotFound = st.Request.OnNotFound
	}
	return leaf, helpers, probs
}

// stepLine is the steps a dataset reads: its own or those of its read, the limits of the read, whether a POST among them only reads, and the index
// of the step the dataset reads (-1 when it cannot be told).
type stepLine struct {
	steps          []Step
	maxReq, maxSec int
	post           bool
	upto           int
}

// stepsOf gives the steps a dataset reads and where it reads them, or the reason it cannot be told.
func (s Source) stepsOf(d Dataset) (line stepLine, probs []stepProblem) {
	bad := func(code *errCode, field, reason string) (stepLine, []stepProblem) {
		return stepLine{upto: -1}, append(probs, stepProblem{code: code, at: []any{field}, field: field, reason: reason})
	}
	line = stepLine{steps: d.Steps, post: d.PostReads}
	switch {
	case len(d.Steps) > 0 && d.Read != "":
		return bad(ecAdStepsInvalid, "read", "is given with steps; a dataset has its own steps or reads those of a read")
	case d.Read != "":
		rd, ok := s.readByID(d.Read)
		if !ok {
			return bad(ecAdReadInvalid, "read", "names no read of the source")
		}
		line.steps, line.maxReq, line.maxSec, line.post = rd.Steps, rd.MaxRequests, rd.MaxSeconds, d.PostReads || rd.PostReads
	}
	line.upto = len(line.steps) - 1
	if d.Step != "" {
		if line.upto = slices.IndexFunc(line.steps, func(st Step) bool { return st.ID == d.Step }); line.upto < 0 {
			return bad(ecAdStepsInvalid, "step", "names no step of the read")
		}
	}
	if line.upto < 0 {
		return bad(ecAdStepsInvalid, "steps", "has no step")
	}
	return line, probs
}

// withStepFields puts the fields of a step that a dataset has too on the dataset, where the dataset does not read them in its own words.
func (d Dataset) withStepFields(st Step) Dataset {
	if st.ResponseFormat != "" {
		d.ResponseFormat = st.ResponseFormat
	}
	if d.MissingArray == "" {
		d.MissingArray = st.MissingArray
	}
	if d.MaxElements == 0 {
		d.MaxElements = st.MaxElements
	}
	return d
}

// stepParent is the parent block of the step k: the values it takes, from the hidden dataset of the step before.
func stepParent(d Dataset, steps []Step, k int) *Parent {
	p := &Parent{Dataset: StepID(d.ID, steps[k-1].ID), Values: map[string]string{}}
	if f := steps[k].From; f != nil {
		for n, v := range f.Values {
			p.Values[n] = v
		}
		if f.Batch != nil {
			b := *f.Batch
			p.Batch = &b
		}
		p.Transform = f.Transform
	}
	return p
}

// hiddenStep is the hidden dataset that reads the step k of a dataset, only for the values the next step takes. It reads with what the dataset
// says of the request (post_reads), so a POST among the steps is checked and sent as the POST of a dataset is.
func hiddenStep(d Dataset, st Step, steps []Step, k int) Dataset {
	no := false
	h := Dataset{ID: StepID(d.ID, st.ID), Kind: "raw", ReceiveMode: ReceiveSnapshot, Collect: &no, PostReads: d.PostReads,
		Request: st.Request, RecordsPath: st.Items, Pagination: st.Pagination}
	h = h.withStepFields(st)
	if k > 0 {
		h.Parent = stepParent(d, steps, k)
	}
	if st.Request != nil {
		h.OnNotFound = st.Request.OnNotFound
	}
	return h
}

var stepIDRe = parentVarRe

// checkStepList checks the steps of a read as a list: their number, their ids, and what each takes from the one before.
func checkStepList(steps []Step, d Dataset) []stepProblem {
	var probs []stepProblem
	add := func(code *errCode, field, reason string, at ...any) {
		probs = append(probs, stepProblem{code: code, at: at, field: field, reason: reason})
	}
	if len(steps) > MaxSteps {
		add(ecAdStepsInvalid, "steps", "has more than 5 steps", "steps")
	}
	seen := map[string]bool{}
	for k, st := range steps {
		if !stepIDRe.MatchString(st.ID) || seen[st.ID] {
			add(ecAdStepsInvalid, "steps.id", "is empty, repeated, or not lower-case letters, digits and _ (starting with a letter)", "steps", k, "id")
		}
		seen[st.ID] = true
		if st.Request == nil {
			add(ecAdStepsInvalid, "steps.request", "is missing", "steps", k, "request")
		}
		probs = append(probs, checkFrom(st, k)...)
	}
	return probs
}

func checkFrom(st Step, k int) []stepProblem {
	var probs []stepProblem
	add := func(field, reason string, at ...any) {
		probs = append(probs, stepProblem{code: ecAdFromInvalid, at: at, field: field, reason: reason})
	}
	switch {
	case k == 0 && st.From != nil:
		add("steps.from", "is given on the first step, which has no step before it", "steps", k, "from")
	case k > 0 && (st.From == nil || len(st.From.Values) == 0):
		add("steps.from.values", "is empty; name the values this step takes from the step before it", "steps", k, "from", "values")
	case k > 0 && len(st.From.Values) > MaxFromValues:
		add("steps.from.values", "has more than 16 names", "steps", k, "from", "values")
	}
	if st.From == nil {
		return probs
	}
	names := make([]string, 0, len(st.From.Values))
	for n := range st.From.Values {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if reason := fromValueProblem(n, st.From.Values[n], k > 1); reason != "" {
			add("steps.from.values."+clip(n, idClipAt), reason, "steps", k, "from", "values", n)
		}
	}
	return append(probs, fromTransformProblems(st, k)...)
}

// fromTransformProblems is what is wrong with the transforms of the values a step takes.
func fromTransformProblems(st Step, k int) []stepProblem {
	var probs []stepProblem
	for _, pr := range valueTransformProblems(st.From.Values, st.From.Transform) {
		probs = append(probs, stepProblem{code: ecAdFromInvalid, at: pr.at("steps", k, "from", "transform"), field: "steps.from.transform." + clip(pr.name, idClipAt), reason: pr.reason})
	}
	return probs
}

// fromValueProblem says why a name and a path of from.values cannot be used, or "". A path with ^ reads the values the step before was asked
// with, which only a step that has a step before it has.
func fromValueProblem(name, path string, hasStepBefore bool) string {
	if !parentVarRe.MatchString(name) {
		return "has a name that is not lower-case letters, digits and _ (starting with a letter)"
	}
	if _, err := ParseValuePath(path, hasStepBefore); err != nil {
		return "has a path that is not read: " + err.Error()
	}
	return ""
}

// stepsConflict says whether the legacy request fields of a dataset that uses steps are more than what the steps make of them. A
// dataset that has been read once has them filled by ExpandSteps, and is read again with the same steps: only a field that is
// different is a conflict.
func stepsConflict(d, leaf Dataset) string {
	switch {
	case d.Request != nil && !reflect.DeepEqual(d.Request, leaf.Request):
		return "request"
	case d.RecordsPath != "" && d.RecordsPath != leaf.RecordsPath:
		return "records_path"
	case d.Pagination != nil && !reflect.DeepEqual(d.Pagination, leaf.Pagination):
		return "pagination"
	case d.Parent != nil && !reflect.DeepEqual(d.Parent, leaf.Parent):
		return "parent"
	}
	return ""
}

// checkReads checks the reads of the source: their ids and their steps.
func (s Source) checkReads(c *collector) {
	seen := map[string]bool{}
	for i, rd := range s.Reads {
		at := ptr("reads", i)
		if !stepIDRe.MatchString(rd.ID) || seen[rd.ID] {
			c.add(ecAdReadInvalid, at+ptr("id"), Params{"source": s.ID, "dataset": "", "read": clip(rd.ID, idClipAt), "field": "id", "reason": "is empty, repeated, or not lower-case letters, digits and _ (starting with a letter)"},
				"source %s: the id of read %d is empty, repeated, or not lower-case letters, digits and _ (starting with a letter)", s.ID, i)
		}
		seen[rd.ID] = true
		if len(rd.Steps) == 0 {
			c.add(ecAdReadInvalid, at+ptr("steps"), Params{"source": s.ID, "dataset": "", "read": rd.ID, "field": "steps", "reason": "has no step"}, "source %s, read %s: has no step", s.ID, rd.ID)
		}
		for _, p := range checkStepList(rd.Steps, Dataset{}) {
			c.add(p.code, at+ptr(p.at...), Params{"source": s.ID, "dataset": "", "read": rd.ID, "field": p.field, "reason": p.reason},
				"source %s, read %s: %s %s", s.ID, rd.ID, p.field, p.reason)
		}
		s.checkStepRequests(c, rd.Steps, rd.PostReads, at+ptr("steps"), stepOwner{read: rd.ID})
	}
}

// normalizeDataset checks a dataset of the source: the way it always was, or, for a dataset that uses steps, as the steps say.
func (s Source) normalizeDataset(c *collector, d Dataset, adapter string, i int) Dataset {
	if !d.UsesSteps() || adapter != AdapterHTTP {
		if d.UsesSteps() {
			c.add(ecAdStepsInvalid, ptr("datasets", i, "steps"), Params{"source": s.ID, "dataset": d.ID, "field": "steps", "reason": "are for a dataset of an http source"},
				"source %s, dataset %s: steps and read are for a dataset of an http source", s.ID, d.ID)
		}
		return d.normalize(c, s.ID, adapter, i)
	}
	leaf, _, probs := s.ExpandSteps(d)
	at := ptr("datasets", i)
	for _, p := range probs {
		c.add(p.code, at+ptr(p.at...), Params{"source": s.ID, "dataset": d.ID, "field": p.field, "reason": p.reason},
			"source %s, dataset %s: %s %s", s.ID, d.ID, p.field, p.reason)
	}
	if field := stepsConflict(d, leaf); field != "" {
		c.add(ecAdStepsInvalid, at+ptr(field), Params{"source": s.ID, "dataset": d.ID, "field": field, "reason": "is given with steps; the steps say it"},
			"source %s, dataset %s: %s is given with steps; the steps say it", s.ID, d.ID, field)
	}
	if len(d.Steps) > 0 {
		s.checkStepRequests(c, d.Steps, d.PostReads, at+ptr("steps"), stepOwner{dataset: d.ID})
	}
	// The dataset itself: its columns, its key and the rest. What its last step says is checked where the step is written.
	sub := &collector{doc: c.doc, adapterFlow: c.adapterFlow}
	nd := leaf.normalize(sub, s.ID, adapter, i)
	for _, e := range sub.list {
		if !isStepPointer(e.Pointer, at) {
			c.list = append(c.list, e)
		}
	}
	nd.Steps, nd.Read, nd.Step, nd.Expand = d.Steps, d.Read, d.Step, d.Expand
	nd.Request, nd.Pagination, nd.RecordsPath, nd.Parent, nd.PostReads = d.Request, d.Pagination, d.RecordsPath, d.Parent, d.PostReads
	nd.ResponseFormat, nd.OnNotFound = d.ResponseFormat, d.OnNotFound
	if d.Expand == "" {
		nd.MissingArray, nd.MaxElements = d.MissingArray, d.MaxElements
	}
	return nd
}

// isStepPointer says whether an error is about a field that the step of a dataset gives (the request, where the records are, the pages,
// the parent), which is checked at the step.
func isStepPointer(pointer, at string) bool {
	for _, f := range []string{"request", "records_path", "pagination", "parent", "response_format", "on_not_found", "post_reads"} {
		if pointer == at+ptr(f) || strings.HasPrefix(pointer, at+ptr(f)+"/") {
			return true
		}
	}
	return false
}

// stepOwner is whose steps are checked: a dataset's own, or a read's.
type stepOwner struct{ dataset, read string }

// checkStepRequests checks each step as the hidden dataset that reads it, at the place where the step is written. The errors say whose step it is
// (the dataset, or the read) and which step, not the name the hidden dataset has.
func (s Source) checkStepRequests(c *collector, steps []Step, post bool, at string, owner stepOwner) {
	hidden := Dataset{ID: "step", PostReads: post}
	for k, st := range steps {
		h := hiddenStep(hidden, st, steps, k)
		h.ID = "step"
		sub := &collector{doc: c.doc, adapterFlow: c.adapterFlow}
		h.normalizeAt(sub, s.ID, AdapterHTTP, at+ptr(k))
		for _, e := range sub.list {
			c.list = append(c.list, owner.relabel(e, st.ID))
		}
		c.omitted += sub.omitted
	}
}

// relabel puts the owner of the step in the place of the hidden dataset in an error: the dataset in the dataset's param and in the message, or the
// read in the read's param where the code has one (and an empty dataset where it has not).
func (o stepOwner) relabel(e DefinitionError, step string) DefinitionError {
	params := Params{}
	for k, v := range e.Params {
		params[k] = v
	}
	label := "dataset " + o.dataset
	if o.read != "" {
		label = "read " + o.read
		if _, has := params["dataset"]; has {
			params["dataset"] = ""
		}
		if codeHasParam(e.Code, "read") {
			params["read"] = o.read
		}
	} else if _, has := params["dataset"]; has {
		params["dataset"] = o.dataset
	}
	e.Params = params
	e.Message = strings.Replace(e.Message, "dataset step", label+", step "+step, 1)
	return e
}

// codeHasParam says whether the table of the codes gives the param to the code.
func codeHasParam(code, param string) bool {
	for _, ec := range ErrorCodes() {
		if ec.Code == code {
			return slices.Contains(ec.Params, param)
		}
	}
	return false
}

// ResolvedSteps are the datasets the reader reads for a dataset that uses steps: the dataset, and the hidden ones before it.
type ResolvedSteps struct {
	Dataset Dataset
	Helpers []Dataset
}

// ResolveSteps gives, for each dataset of the source that uses steps, what the reader reads, with the defaults that the checks of a
// dataset fill in. The definition has passed the checks already.
func (s Source) ResolveSteps() map[string]ResolvedSteps {
	out := map[string]ResolvedSteps{}
	for i, d := range s.Datasets {
		if !d.UsesSteps() || s.Adapter != AdapterHTTP {
			continue
		}
		leaf, helpers, _ := s.ExpandSteps(d)
		c := newCollector(DocumentSource)
		c.adapterFlow = true
		rs := ResolvedSteps{Dataset: leaf.normalize(c, s.ID, AdapterHTTP, i)}
		for _, h := range helpers {
			rs.Helpers = append(rs.Helpers, h.normalize(c, s.ID, AdapterHTTP, i))
		}
		// The dataset keeps the columns and the other fields the definition gave; only the fields of the step are the step's.
		rs.Dataset.Steps, rs.Dataset.Read, rs.Dataset.Step, rs.Dataset.Expand = d.Steps, d.Read, d.Step, d.Expand
		out[d.ID] = rs
	}
	return out
}
