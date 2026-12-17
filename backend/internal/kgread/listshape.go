package kgread

import "github.com/ysk6506/praxium/backend/internal/query"

// ListShape splits the data of a read that answers a list into the rows and the rest (ADR-0253 decision 1): the rows are the whole of data, and the rest is
// what rides beside them in meta (the counts per type of a search, the object a walk starts from, the objects a batch did not find, the two versions of a
// difference). The REST answers and the tools of the MCP interface give a list by it and so give the same one. ok is false for an answer that is one thing.
func ListShape(data any) (rows any, rest map[string]any, ok bool) {
	switch d := data.(type) {
	case query.FindData:
		rest = map[string]any{}
		if d.HasCounts {
			rest["counts_by_type"] = nonNil(d.CountsByType)
		}
		return nonNil(d.Items), rest, true
	case query.NeighborsData:
		rest = map[string]any{"object": d.Object, "groups": nonNil(d.Groups)}
		if d.ResolvedFrom != "" {
			rest["resolved_from"] = d.ResolvedFrom
		}
		return nonNil(d.Items), rest, true
	case query.ReachData:
		rest = map[string]any{"object": d.Object}
		if d.ResolvedFrom != "" {
			rest["resolved_from"] = d.ResolvedFrom
		}
		return nonNil(d.Items), rest, true
	case query.BatchGetData:
		return nonNil(d.Items), map[string]any{"not_found": nonNil(d.NotFound)}, true
	case query.DiffData:
		return nonNil(d.Items), map[string]any{"from": d.From, "to": d.To, "counts": d.Counts}, true
	case query.FlappingData:
		return nonNil(d.Groups), map[string]any{"from_change_seq": d.FromSeq, "to_change_seq": d.ToSeq, "lines_read": d.LinesRead,
			"window_truncated": d.Truncated, "flapping_states": d.Flapping}, true
	}
	return nil, nil, false
}

// nonNil is the list as a list: a list that has nothing in it is [] and not null.
func nonNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}
