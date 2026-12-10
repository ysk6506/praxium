package lineage

// The objectives and the rules of the alerts in the lineage (ADR-0219). An objective is about a feed, an object type or an attribute, and a rule of the alerts
// may be about a resource and an objective: they depend on what they are about, as a saved query depends on the types it reads, and a change that takes the
// thing away leaves them judging nothing. They are nodes of their items, read from the node they are about.

// The kinds of a node of a monitor (they are added to the kinds of the node).
const (
	NodeObjective = "objective"
	NodeAlertRule = "alert_rule"
)

// MonitorDoc is an objective or a rule of the alerts of the definition set with what it is about, as the caller worked it out: the nodes of the lineage it
// reads (Targets, by the id of the node: the feed, the object type or the attribute) and, for a rule, the objective it is about.
type MonitorDoc struct {
	ItemID string
	// Kind is the item kind of the definition (ItemKind).
	Kind string
	// Alert says the document is a rule of the alerts and not an objective.
	Alert bool
	// Name is the id of the objective or of the rule.
	Name    string
	Targets []string
	// Objective is the id of the objective a rule is about, empty for a rule that names none.
	Objective string
}

// monitorNode is the node of an objective or a rule by its kind and its id.
func monitorNode(alert bool, name string) (id, nodeKind string) {
	if alert {
		return "alert_rule:" + name, NodeAlertRule
	}
	return "objective:" + name, NodeObjective
}

// isMonitor says whether a kind of node is an objective or a rule of the alerts.
func isMonitor(kind string) bool { return kind == NodeObjective || kind == NodeAlertRule }

// addMonitors puts the objectives and the rules of the alerts in the graph: each is a node of its item, read from the nodes it is about that the graph has, and
// a rule is read from the objective it names. A thing it is about that the graph does not have gives no edge (the check of the set refuses it: the node is not
// there to be read).
func (g *Graph) addMonitors(docs []MonitorDoc) {
	for _, d := range docs {
		g.items[d.ItemID] = ItemRef{ItemID: d.ItemID, Kind: d.Kind, Name: d.Name}
		id, kind := monitorNode(d.Alert, d.Name)
		g.addNode(Node{ID: id, Kind: kind, Name: d.Name, ItemID: d.ItemID})
		for _, t := range d.Targets {
			if _, ok := g.nodes[t]; ok {
				g.addEdge(Edge{Kind: EdgeReads, From: t, To: id, Via: d.Name, ItemID: d.ItemID, Role: "target"})
			}
		}
	}
	for _, d := range docs {
		if !d.Alert || d.Objective == "" {
			continue
		}
		oid, _ := monitorNode(false, d.Objective)
		id, _ := monitorNode(true, d.Name)
		if _, ok := g.nodes[oid]; ok {
			g.addEdge(Edge{Kind: EdgeReads, From: oid, To: id, Via: d.Name, ItemID: d.ItemID, Role: "objective"})
		}
	}
}

// HasNode says whether the graph has the node.
func (g *Graph) HasNode(id string) bool {
	_, ok := g.nodes[id]
	return ok
}
