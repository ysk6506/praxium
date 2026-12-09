package lineage

import "sort"

// Produced is what the definitions make, read off the lineage: the object types, the attributes of them and the feeds, with the type each feed makes
// and the attributes it fills (ADR-0201). It is the list "what does nobody read" is asked of.
type Produced struct {
	Types      []string
	Attributes []ProducedAttribute
	Feeds      []ProducedFeed
}

// ProducedAttribute is an attribute of a type the definitions fill.
type ProducedAttribute struct{ Type, Attribute string }

// ProducedFeed is a feed with the type it makes, the item that holds it and the attributes it fills.
type ProducedFeed struct {
	ID, ObjectType, ItemID string
	Attributes             []string
}

// Produced lists what the definitions make, each list in order.
func (g *Graph) Produced() Produced {
	var p Produced
	typeSeen := map[string]bool{}
	attrSeen := map[ProducedAttribute]bool{}
	for _, id := range g.order {
		n := g.nodes[id]
		switch n.Kind {
		case NodeObjectType:
			if !typeSeen[n.ObjectType] {
				typeSeen[n.ObjectType] = true
				p.Types = append(p.Types, n.ObjectType)
			}
		case NodeAttribute:
			a := ProducedAttribute{n.ObjectType, n.Attribute}
			if !attrSeen[a] {
				attrSeen[a] = true
				p.Attributes = append(p.Attributes, a)
			}
		case NodeFeed:
			f := ProducedFeed{ID: n.Name, ObjectType: n.ObjectType, ItemID: n.ItemID}
			for _, i := range g.out[id] {
				e := g.edges[i]
				if e.Kind != EdgeProduces {
					continue
				}
				if to := g.nodes[e.To]; to != nil && to.Kind == NodeAttribute {
					f.Attributes = append(f.Attributes, to.Attribute)
				}
			}
			sort.Strings(f.Attributes)
			p.Feeds = append(p.Feeds, f)
		}
	}
	sort.Strings(p.Types)
	sort.Slice(p.Attributes, func(i, j int) bool {
		if p.Attributes[i].Type != p.Attributes[j].Type {
			return p.Attributes[i].Type < p.Attributes[j].Type
		}
		return p.Attributes[i].Attribute < p.Attributes[j].Attribute
	})
	sort.Slice(p.Feeds, func(i, j int) bool { return p.Feeds[i].ID < p.Feeds[j].ID })
	return p
}
