package kgsql

import "sort"

// sortSelect is the columns of a part: the object and the value of each key of the sort.
func (r *Reader) sortSelect(p *findPlan, root *typeInfo, b *binder) string {
	sel := "SELECT o.id AS id, o.ref AS ref, o.type AS type, o.name AS name"
	for i, sp := range p.sorts {
		expr := r.sortExpr(sp, root, b)
		if sp.col(i).cast() == "text" {
			expr = "(" + expr + `) COLLATE "C"`
		}
		sel += ", " + expr + " AS " + sp.col(i).name
	}
	return sel
}

// sortsAttribute says whether a key of the sort is an attribute, which is read from the view of the type.
func (p *findPlan) sortsAttribute() bool {
	for _, sp := range p.sorts {
		if sp.props != nil {
			return true
		}
	}
	return false
}

// viewsOf are the names the views say for the types a root covers that may match.
func (r *Reader) viewsOf(p *findPlan, root *typeInfo) []string {
	var out []string
	for _, t := range p.candidates {
		if t.ancestors[root.typ.ID] {
			out = append(out, t.view)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		out = []string{root.view}
	}
	return out
}
