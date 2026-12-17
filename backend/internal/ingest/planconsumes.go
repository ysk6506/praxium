package ingest

// Consumes says whether anything of the mapping reads the dataset: a feed (or a link condition, which makes a feed) that reads it, or a refinement that
// a feed reads and that takes it as its input, as the second input of a join or as an input of a union, however many refinements and derived datasets
// lie between. A refinement that begins with a row operation reads the derived dataset the plan made of it, and the inputs of that operation are in the
// make of the derived dataset (derived.go), not in the refinement. A dataset that nothing reads gives its records no object and no link, so what the run
// keeps of them can never change by what the mapping says.
func (p *Plan) Consumes(dataset string) bool {
	read := map[string]bool{}
	var queue []string
	take := func(id string) {
		if id != "" && !read[id] {
			read[id] = true
			queue = append(queue, id)
		}
	}
	for _, f := range p.Mapping.Feeds {
		take(f.Dataset)
	}
	for _, f := range p.feedDefs {
		take(f.Dataset)
	}
	refs := map[string]Refinement{}
	for _, r := range p.refs {
		refs[r.ID] = r
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if r, ok := refs[id]; ok {
			take(r.Input)
			for _, op := range r.Ops {
				take(op.With)
				for _, in := range op.Inputs {
					take(in)
				}
			}
		}
		if spec := p.derived[id]; spec != nil {
			for _, in := range spec.inputs {
				take(in.id)
				take(in.root)
			}
		}
	}
	return read[dataset]
}
