package ingest

import (
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// checkSensitivity refuses an attribute that is less sensitive than the column it reads, unless the mapping gives a reason
// to lower it (AttrMap.LowerSensitivity); the admin approves a change of the definitions that has one (REQ-173).
func (p *Plan) checkSensitivity(fp *feedPlan, a AttrMap, pr model.Property, at string, colOK bool) {
	if !colOK || !fp.colsOK {
		return
	}
	col := p.sens[fp.feed.Dataset].of(a.Column)
	if pr.EffectiveSensitivity().Rank() >= col.Rank() || strings.TrimSpace(a.LowerSensitivity) != "" {
		return
	}
	p.errs.add(ecMapAttrSensitivity, at+ptr("attribute"), Params{"feed": fp.feed.ID, "attribute": a.Attribute, "column": a.Column,
		"column_sensitivity": string(col), "attribute_sensitivity": string(pr.EffectiveSensitivity())},
		"feed %s: attribute %s is %s and reads column %q, which is %s; an attribute is not less sensitive than its column. Say why in lower_sensitivity, and the admin approves it",
		fp.feed.ID, a.Attribute, pr.EffectiveSensitivity(), a.Column, col)
}
