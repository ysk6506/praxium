package lineage

// Reach gives the ids of the nodes that a node reaches, not the node itself, in the order of the graph: down with the flow of the data (what is made of
// it) or up against it (what it is made of). A node the graph does not have reaches none. The health of the data follows it (ADR-0203).
func (g *Graph) Reach(id, dir string) []string {
	if g.nodes[id] == nil || dir != Down && dir != Up {
		return nil
	}
	seen := g.reach([]string{id}, dir == Down)
	delete(seen, id)
	var out []string
	for _, n := range g.order {
		if seen[n] {
			out = append(out, n)
		}
	}
	return out
}
