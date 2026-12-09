package httpapi

// checkValues serves POST /v1/kgs/{kg}/value-checks (REQ-226).
func (c *call) checkValues() {
	ans, p := c.v().read.CheckValues(c.r.Context(), c.request(), c.body())
	c.answer(ans.Data, ans.Meta, p)
}
