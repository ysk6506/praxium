package lineage

// The saved queries and the edge definitions in the lineage (ADR-0208).

// QueryDoc is a saved query or an edge definition of the definition set with what its text reads, as the caller worked it out (a reading of the names in the text,
// so it errs wide): the object types, and for a saved query the edge definitions whose views it names. Kind is the item kind of the definition (ItemKind).
type QueryDoc struct {
	ItemID string
	Kind   string
	// Edge says the document is an edge definition and not a saved query.
	Edge bool
	// Name is the id of the saved query or of the edge definition.
	Name  string
	Types []string
	Edges []string
}

// queryNode is the node of a saved query or an edge definition by its kind and its id.
func queryNode(edge bool, name string) (id, nodeKind string) {
	if edge {
		return "edge_definition:" + name, NodeEdgeDefinition
	}
	return "saved_query:" + name, NodeSavedQuery
}

// addQueries puts the saved queries and the edge definitions in the graph: each is a node of its item, read from the object types its text names, and a saved
// query is read from the edge definitions whose views it names.
func (g *Graph) addQueries(docs []QueryDoc) {
	for _, d := range docs {
		g.items[d.ItemID] = ItemRef{ItemID: d.ItemID, Kind: d.Kind, Name: d.Name}
		id, kind := queryNode(d.Edge, d.Name)
		g.addNode(Node{ID: id, Kind: kind, Name: d.Name, ItemID: d.ItemID})
		for _, t := range d.Types {
			tid := "type:" + t
			g.addNode(Node{ID: tid, Kind: NodeObjectType, Name: t, ObjectType: t})
			g.addEdge(Edge{Kind: EdgeReads, From: tid, To: id, Via: d.Name, ItemID: d.ItemID})
		}
	}
	for _, d := range docs {
		id, _ := queryNode(d.Edge, d.Name)
		for _, e := range d.Edges {
			eid, _ := queryNode(true, e)
			if _, ok := g.nodes[eid]; ok {
				g.addEdge(Edge{Kind: EdgeReads, From: eid, To: id, Via: d.Name, ItemID: d.ItemID, Role: "edge_view"})
			}
		}
	}
}
