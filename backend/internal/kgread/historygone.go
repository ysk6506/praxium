package kgread

import (
	"context"
	"errors"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The answer to a read of a point the retention of the history has deleted (ADR-0240).

// refuseQuery is the problem of a refusal of the query layers (a QueryRefused) or of a read of a point the retention has deleted; nil for any other error.
func (s *Service) refuseQuery(req Request, err error) *Problem {
	var refused *QueryRefused
	if errors.As(err, &refused) {
		if refused.Reason == "history_gone" && refused.Floor > 0 {
			return s.historyExpired(req, "", refused.Floor, refused.FloorAt)
		}
		return refusedQuery(refused, req.KG)
	}
	if gone, ok := graph.HistoryGoneOf(err); ok {
		return s.historyExpired(req, gone.Requested, gone.Floor, gone.FloorAt)
	}
	return nil
}

// historyExpired is the answer to a read of a point the retention has deleted (ADR-0240): what was asked for, and the oldest change number that can be read and
// when it was applied. The number counts the changes of the whole KG, hidden ones too, so a caller that does not read the KG whole is told the time alone.
func (s *Service) historyExpired(req Request, requested string, floor int64, at time.Time) *Problem {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	whole, p := s.WholeKG(ctx, req)
	return HistoryExpired(requested, floor, at, p == nil && whole)
}

// HistoryExpired is the problem of a read of a point the retention has deleted: stale.history_expired, with what was asked for, the time of the oldest point that
// can be read and, for a caller that reads the KG whole, its change number.
func HistoryExpired(requested string, floor int64, at time.Time, whole bool) *Problem {
	params := map[string]any{}
	if requested != "" {
		params["requested"] = requested
	}
	if !at.IsZero() {
		params["oldest_readable_at"] = at.UTC().Format("2006-01-02T15:04:05Z")
	}
	if whole {
		params["oldest_readable_seq"] = floor
	}
	return &Problem{Code: "stale.history_expired", Params: params}
}
