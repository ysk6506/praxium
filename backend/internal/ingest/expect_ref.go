package ingest

import (
	"strings"
)

// The references expectation (REQ-170): the values of a column are values of a column of another dataset of the source. The two sides are not received together, so the
// values of each go to a spool while the datasets come in, and when every dataset is in the two spools are read in order and the values that the other side lacks are
// counted. What it holds does not grow with the rows.

// refCheck is one references expectation of a dataset or of a feed: the judge it is the expectation of, its number in the judge, the values of the column
// (the judge's spool) and the values of the column it refers to.
type refCheck struct {
	owner *judge
	item  int
	right *spool
	// line is the place of the dataset of the owner in the report, and target the dataset it refers to.
	target string
}

// refChecks are the references expectations of a receiving, found by the dataset whose values are the right side.
type refChecks struct {
	all      []*refCheck
	byTarget map[string][]*refCheck
	columns  map[string]map[string]int
}

func newRefChecks(p *Plan) *refChecks {
	r := &refChecks{byTarget: map[string][]*refCheck{}, columns: map[string]map[string]int{}}
	for _, ds := range p.Source.Datasets {
		idx := map[string]int{}
		for i, c := range ds.Columns {
			idx[c.Name] = i
		}
		r.columns[ds.ID] = idx
	}
	return r
}

// add notes the references expectations of a judge.
func (r *refChecks) add(env *judgeEnv, j *judge) error {
	if j == nil {
		return nil
	}
	for i, e := range j.items {
		if e.Kind != ExpectReferences {
			continue
		}
		right, err := env.newSpool()
		if err != nil {
			return err
		}
		c := &refCheck{owner: j, item: i, right: right, target: e.References.Dataset}
		r.all = append(r.all, c)
		r.byTarget[c.target] = append(r.byTarget[c.target], c)
	}
	return nil
}

// page puts the values of the columns the other datasets refer to, of the records of a page of the dataset, in their spools.
func (r *refChecks) page(dataset string, sp StagePage) error {
	if r == nil {
		return nil
	}
	for _, c := range r.byTarget[dataset] {
		at, ok := r.columns[dataset][c.owner.items[c.item].References.Column]
		if !ok {
			continue
		}
		for _, rec := range sp.Records {
			if at < len(rec.Fields) && !trimmedEmpty(rec.Fields[at]) {
				if err := c.right.add(strings.TrimSpace(rec.Fields[at]), "", nil); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// ProblemExpectationUnjudged is the problem of a references expectation whose other dataset was not received to its end in the run, so that nothing could be said
// of it: it is counted once, in the dataset of the expectation.
const ProblemExpectationUnjudged = "expectation_unjudged"

// finish judges every references expectation once the datasets are in: their violations are added to the problems of the line of the dataset of the
// expectation, and the first failing one is the error.
func (r *refChecks) finish(rep *IntakeReport) error {
	if r == nil {
		return nil
	}
	var failed *ExpectationError
	for _, c := range r.all {
		line := rep.line(c.owner.dataset)
		n, judged, err := c.violations(rep)
		if err != nil {
			return err
		}
		e := c.owner.items[c.item]
		switch {
		case line == nil:
		case !judged:
			if line.Problems == nil {
				line.Problems = map[string]int{}
			}
			line.Problems[ProblemExpectationUnjudged]++
		case n > 0:
			failed = c.owner.report(line, e, n, failed)
		}
	}
	if failed != nil {
		return failed
	}
	return nil
}

// violations counts the values of the left side the right side lacks; judged is false when the dataset it refers to was not received whole in the run.
func (c *refCheck) violations(rep *IntakeReport) (n int, judged bool, err error) {
	left := c.owner.uniq[c.item]
	defer left.remove()
	defer c.right.remove()
	target := rep.line(c.target)
	if target == nil || !target.Complete {
		return 0, false, nil
	}
	lsrc, err := left.open()
	if err != nil {
		return 0, false, err
	}
	defer lsrc.close()
	rsrc, err := c.right.open()
	if err != nil {
		return 0, false, err
	}
	defer rsrc.close()
	n, err = countMissing(lsrc, newPeeked(rsrc))
	return n, err == nil, err
}

// countMissing counts the values of the left side, both read in order, that the right side does not have.
func countMissing(lsrc recSource, right *peeked) (int, error) {
	n := 0
	for {
		l, ok, err := lsrc.next()
		if err != nil {
			return 0, err
		}
		if !ok {
			return n, right.err
		}
		for {
			r, ok := right.head()
			if !ok || r.sort >= l.sort {
				break
			}
			right.take()
		}
		if r, ok := right.head(); !ok || r.sort != l.sort {
			n++
		}
	}
}

// line is the line of the report of a dataset, nil when the dataset was not received.
func (rep *IntakeReport) line(dataset string) *DatasetIntake {
	for i := range rep.Datasets {
		if rep.Datasets[i].Dataset == dataset {
			return &rep.Datasets[i]
		}
	}
	return nil
}
