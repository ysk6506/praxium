package ingest

// ObjectTypeNos are the numbers of the object types of the model the plan was compiled by, in order. A trial ingest (ADR-0245) makes the tables of the
// types a KG does not have yet from them.
func (p *Plan) ObjectTypeNos() []int {
	if p == nil || p.reg == nil {
		return nil
	}
	types := p.reg.ObjectTypes()
	out := make([]int, 0, len(types))
	for _, t := range types {
		out = append(out, t.TypeNo)
	}
	return out
}
