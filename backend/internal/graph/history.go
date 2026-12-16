package graph

import (
	"context"
	"errors"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What the history keeps (ADR-0240). The retention deletes the history and the records of change that are older than its period, and says up to which change
// number it did. A read under that number is refused with a HistoryGone (its code is CodeNotReadable, as it was before the retention existed), and the error says the oldest number that can be read.

// HistoryBounds are the numbers under which a KG keeps nothing of its history.
type HistoryBounds struct {
	// Floor is the oldest change number that a past read may ask for (the history_floor of the head); 0 is from the beginning.
	Floor int64
	// FloorAt is when the change of the floor was applied, the zero time when the floor is 0.
	FloorAt time.Time
	// FeedFloor is the change number a follower has to be at or above to go on reading the records of change after it: under it, records of change are deleted
	// (the larger of the floor of the history and the floor of the light changes).
	FeedFloor int64
}

// Bounds is the part of a store that says what the history keeps. A store that deletes nothing need not have it.
type Bounds interface {
	HistoryBounds(ctx context.Context, kg KGID) (HistoryBounds, error)
}

// HistoryGone is the error of a read under the floor of the history. It carries what the answer tells the caller.
type HistoryGone struct {
	// Requested is the change number or the version id that was asked for.
	Requested string
	Floor     int64
	FloorAt   time.Time
	err       *kernel.Error
}

// NewHistoryGone makes the error of a read of requested (a number or a version id) under the floor.
func NewHistoryGone(requested string, floor int64, at time.Time) error {
	return &HistoryGone{Requested: requested, Floor: floor, FloorAt: at,
		err: kernel.Errorf(CodeNotReadable, "the history no longer keeps %q; the oldest change number that can be read is %d", requested, floor)}
}

func (e *HistoryGone) Error() string { return e.err.Error() }
func (e *HistoryGone) Unwrap() error { return e.err }

// HistoryGoneOf is the HistoryGone an error holds, if it does.
func HistoryGoneOf(err error) (*HistoryGone, bool) {
	var h *HistoryGone
	if errors.As(err, &h) {
		return h, true
	}
	return nil, false
}
