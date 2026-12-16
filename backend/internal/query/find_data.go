package query

import "encoding/json"

// FindData is the body of the answer of find.
type FindData struct {
	// CountsByType is the matches per type; it is in the answer only when it was asked for (HasCounts): with shape summary or counts_by_type=true.
	CountsByType []TypeCount `json:"-"`
	HasCounts    bool        `json:"-"`
	Items        []FindItem  `json:"items,omitempty"`
}

// MarshalJSON leaves counts_by_type out when it was not asked for (ADR-0241).
func (d FindData) MarshalJSON() ([]byte, error) {
	counts := append([]TypeCount{}, d.CountsByType...)
	for i := range counts {
		if counts[i].CountRelation == "" {
			counts[i].CountRelation = TotalEqual
		}
	}
	out := struct {
		CountsByType []TypeCount `json:"counts_by_type,omitempty"`
		Items        []FindItem  `json:"items,omitempty"`
	}{Items: d.Items}
	if !d.HasCounts {
		return json.Marshal(out)
	}
	return json.Marshal(struct {
		CountsByType []TypeCount `json:"counts_by_type"`
		Items        []FindItem  `json:"items,omitempty"`
	}{counts, d.Items})
}
