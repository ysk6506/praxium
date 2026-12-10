package httpapi

// The entity tag of an alert issue (ADR-0225): what the three actions change (the occurrence that is open, who took it, until when it is held back) and what ends it.
// How the issue's members move does not change the tag, so a person who read the issue is not refused for the health of a resource that moved on.
var alertTagFields = []string{"issue_id", "state", "recurrence", "resolved_at", "acknowledged_by", "acknowledged_at", "silenced_until"}

// alertTag is the entity tag of an issue as its view tells it.
func alertTag(view map[string]any) string { return tagOfFields(pick(view, alertTagFields...)) }

// alertViewWithTag is the view of an issue that goes into a list or an answer: the tag to change it by sits beside the fields.
func alertViewWithTag(m map[string]any) map[string]any {
	m["etag"] = alertTag(m)
	return m
}

// alertIfMatch holds an action on an issue to the tag the caller read it with, over the issue as it is now. An issue the caller does not see is not found.
func (c *call) alertIfMatch(id string) bool {
	d, p := c.v().read.AlertGet(c.r.Context(), c.subject, c.trace, id)
	if p != nil {
		c.failProblem(p)
		return false
	}
	return c.ifMatch(alertTag(d.View.JSON()))
}

// alertTagNow sets the ETag header to the tag the issue has after an action (left out when the issue cannot be read again).
func (c *call) alertTagNow(id string) {
	if d, p := c.v().read.AlertGet(c.r.Context(), c.subject, c.trace, id); p == nil {
		c.w.Header().Set("ETag", alertTag(d.View.JSON()))
	}
}
