package ingest

// The expectations of a dataset and of its feeds, put together for a receiving (REQ-170). The expectations of a feed judge the rows the feed reads: the rows of
// the view it is of (the dataset or a refinement of it, or a derived dataset), after the refinements, and not the rows a rule filtered out on the way, since
// those feed nothing. A violation is counted in the problems of the dataset the feed reads, and a failing one ends the run with the feed named.

// feedJudge is the judge of the expectations of a feed, with the dataset (or refinement) whose rows it judges.
type feedJudge struct {
	dataset string
	view    int
	j       *judge
}

// setFeedJudges gives the Preparer the judges of the feeds of its dataset, by the place of each feed's view among the views of the Preparer.
func (pr *Preparer) setFeedJudges(list []*feedJudge) {
	for _, fj := range list {
		fj.view = pr.ids[fj.dataset]
	}
	pr.fjudges = list
}

// datasetJudges are the judge of a dataset and the judges of the feeds that read it.
type datasetJudges struct {
	dataset *judge
	feeds   []*feedJudge
}

// prepare makes the judges of every dataset of the source before the first is received: a references expectation needs the values of the dataset it refers to,
// which may come in before the dataset that has the expectation.
func (env *judgeEnv) prepare() error {
	env.judges = map[string]datasetJudges{}
	for _, ds := range env.plan.Source.Datasets {
		if ds.Helper() {
			continue
		}
		j, f, err := env.makeJudges(ds)
		if err != nil {
			return err
		}
		env.judges[ds.ID] = datasetJudges{dataset: j, feeds: f}
	}
	return nil
}

// judgesOf gives the judge of the expectations of a dataset and the judges of the expectations of the feeds that read it.
func (env *judgeEnv) judgesOf(ds Dataset) (*judge, []*feedJudge, error) {
	d := env.judges[ds.ID]
	return d.dataset, d.feeds, nil
}

// makeJudges makes the judge of the expectations of a dataset and the judges of the expectations of the feeds that read it.
func (env *judgeEnv) makeJudges(ds Dataset) (*judge, []*feedJudge, error) {
	columns := make([]string, len(ds.Columns))
	for i, c := range ds.Columns {
		columns[i] = c.Name
	}
	judged, err := env.newJudge(ds.ID, "", ds.Expectations, columns)
	if err != nil {
		return nil, nil, err
	}
	if err := env.refs.add(env, judged); err != nil {
		return nil, nil, err
	}
	var feeds []*feedJudge
	for _, f := range env.plan.Mapping.Feeds {
		if len(f.Expectations) == 0 || env.plan.roots[f.Dataset] != ds.ID {
			continue
		}
		j, err := env.newJudge(ds.ID, f.ID, f.Expectations, nil)
		if err != nil {
			return nil, nil, err
		}
		if err := env.refs.add(env, j); err != nil {
			return nil, nil, err
		}
		feeds = append(feeds, &feedJudge{dataset: f.Dataset, j: j})
	}
	return judged, feeds, nil
}

// judgePage judges the records of a page of a dataset, and puts the values the references of other datasets point to in their spools.
func (env *judgeEnv) judgePage(ds Dataset, judged *judge, sp StagePage) error {
	for _, rec := range sp.Records {
		if err := judged.cells(rec.Fields); err != nil {
			return err
		}
	}
	return env.refs.page(ds.ID, sp)
}

// doneJudging is called when the dataset is received whole: the judge of the dataset and then those of its feeds say their violations, and the first failing
// expectation is the error.
func doneJudging(line *DatasetIntake, judged *judge, feeds []*feedJudge) error {
	failed := judged.done(line)
	for _, fj := range feeds {
		if err := fj.j.done(line); err != nil && failed == nil {
			failed = err
		}
	}
	return failed
}
