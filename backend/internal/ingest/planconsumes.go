package ingest

// Consumes says whether anything of the mapping reads the dataset: a feed (or a link condition, which makes a feed) that reads it, or a refinement that
// a feed reads and that takes it as its input, as the second input of a join or as an input of a union, however many refinements lie between.
// A dataset that nothing reads gives its records no object and no link, so what the run keeps of them can never change by what the mapping says.
func (p *Plan) Consumes(dataset string) bool {
	read := map[string]bool{}
	for _, f := range p.Mapping.Feeds {
		read[f.Dataset] = true
	}
	for _, f := range p.feedDefs {
		read[f.Dataset] = true
	}
	for grew := true; grew; {
		grew = false
		for _, r := range p.refs {
			if !read[r.ID] {
				continue
			}
			inputs := []string{r.Input}
			for _, op := range r.Ops {
				inputs = append(inputs, op.With)
				inputs = append(inputs, op.Inputs...)
			}
			for _, in := range inputs {
				if in != "" && !read[in] {
					read[in], grew = true, true
				}
			}
		}
	}
	return read[dataset]
}
