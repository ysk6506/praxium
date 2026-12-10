package httpapi

// The catalogs of the definitions (ADR-0222, REQ-1271): the lists a document chooses its values from.

// getCatalog serves GET /v1/catalog/{catalog_name}: a list a document of the definitions chooses its values from, made from the lists the checks use.
func (c *call) getCatalog() {
	if c.s.defKinds == nil {
		c.notFound("catalog", c.r.PathValue("catalog_name"))
		return
	}
	name := c.r.PathValue("catalog_name")
	for _, cat := range c.s.defKinds.Catalogs() {
		if cat.Name != name {
			continue
		}
		d := &listDef{filters: map[string][]string{"id": opsText, "applies_to": opsEqIn}, sorts: []string{"id"},
			outFields: []string{"applies_to", "attributes", "description", "fields", "id"}}
		for _, it := range cat.Items {
			fields := []map[string]any{}
			for _, f := range it.Fields {
				fields = append(fields, map[string]any{"name": f.Name, "required": f.Required})
			}
			attrs := it.Attributes
			if attrs == nil {
				attrs = map[string]any{}
			}
			d.rows = append(d.rows, row{id: it.ID, vals: map[string]any{"id": it.ID, "applies_to": nonNilStrings(it.AppliesTo)},
				out: map[string]any{"id": it.ID, "description": it.Description, "applies_to": nonNilStrings(it.AppliesTo), "fields": fields, "attributes": attrs}})
		}
		c.serveList(d, "definition-catalogs", quote(fingerprint("catalog", name)), map[string]any{"catalog": name, "description": cat.Description})
		return
	}
	c.notFound("catalog", name)
}

// listCatalogs serves GET /v1/catalog: the catalogs of the registry and, where the server has the kinds of definition, the catalogs of the definitions.
func (c *call) listCatalogs() {
	d := *c.v().lists.catalogs
	d.rows = append([]row{}, d.rows...)
	if c.s.defKinds != nil {
		for _, cat := range c.s.defKinds.Catalogs() {
			d.rows = append(d.rows, row{id: cat.Name, vals: map[string]any{},
				out: map[string]any{"name": cat.Name, "href": "/v1/catalog/" + cat.Name, "description": cat.Description}})
		}
	}
	listWith(c, &d)
}
