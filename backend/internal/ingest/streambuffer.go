package ingest

import (
	"context"
	"time"
)

// The buffer of the events of a stream (REQ-125, REQ-127, ADR-0227). An event that is taken in is written to the record of runs before the sender is
// told so (ADR-0212), and a run that applies events takes its rows over from there in the same transaction that keeps its input, so that a server that
// is restarted still has them and no event is applied twice by two runs. The service asks this of the record; the record is pgingest.Store.

// StreamLimits are how many events the buffer holds that no run has applied: for all the sources, and for one source (so that one that is sent
// to hard does not fill the room of the others).
type StreamLimits struct {
	Total, PerSource int
}

// StreamAdd is what taking events in came to: how many were kept, how many were an event the buffer had already (the same id of the same source;
// one that was applied lately is remembered too), and Full when the buffer would hold more than its limit with them (nothing of the push is kept
// then, and Which says which limit: "source" or "total").
type StreamAdd struct {
	Accepted, Duplicate int
	Full                bool
	Which               string
}

// StreamStored is an event of the buffer with the place it has in it and when it was taken in.
type StreamStored struct {
	Seq      int64
	Received time.Time
	Event    ChangeEvent
}

// StreamDue is a source that has events waiting: how many, and when the oldest was taken in.
type StreamDue struct {
	KG, Source string
	Waiting    int
	Oldest     time.Time
}

// StreamSettle says how the rows of the runs that are over are settled: how long the id of an applied event is remembered (so that a repeat inside
// it is told from a new event), and how many times a run may fail with the same events before they are dropped.
type StreamSettle struct {
	Window      time.Duration
	MaxAttempts int
}

// StreamSettled is what a settle did: events applied (their ids stay for the window), given back to the buffer to be tried again, dropped, and
// ids forgotten after the window.
type StreamSettled struct {
	Applied, Returned, Dropped, Forgotten int
}

// StreamLag is how long the events of a run waited between being taken in and the end of the run: the number of events, the longest and the mean wait.
type StreamLag struct {
	Events    int
	Max, Mean time.Duration
}

// StreamBuffer is the record of runs as the stream asks of it. Every method is a statement or a transaction of the database.
type StreamBuffer interface {
	// AddStream keeps the events of a push (all or none) and says how many were new. kg is the reference of the KG as the sender's entrance gave it.
	AddStream(ctx context.Context, kg, source string, events []StreamEventIn, now time.Time, lim StreamLimits) (StreamAdd, error)
	// NextStream gives the oldest events of the source that no run has taken, up to limit, in the order they came.
	NextStream(ctx context.Context, kg, source string, limit int) ([]StreamStored, error)
	// KeepStreamRun gives the events (by their seq) to the run and keeps the input of the run, in one transaction. It fails when some of them are
	// not there or are another run's.
	KeepStreamRun(ctx context.Context, no int64, seqs []int64) error
	// ReadStreamRun gives the events a run took, in the order they came (for the server that takes the run over).
	ReadStreamRun(ctx context.Context, no int64) ([]ChangeEvent, error)
	// DueStreams lists the sources that have events no run has taken, with how many and since when, oldest first.
	DueStreams(ctx context.Context) ([]StreamDue, error)
	// WaitingStream is how many events of the source wait for a run to take them.
	WaitingStream(ctx context.Context, kg, source string) (int, error)
	// SettleStreams settles the rows of the runs that are over, as StreamSettle says, and forgets the ids that are past the window.
	SettleStreams(ctx context.Context, now time.Time, o StreamSettle) (StreamSettled, error)
	// StreamRunLag says how long the events of the run waited, by the time it ended; zero events for a run that has none (or that was settled).
	StreamRunLag(ctx context.Context, no int64, end time.Time) (StreamLag, error)
}

// StreamEventIn is an event as a push gives it to the buffer: the event and when the sender says it was seen.
type StreamEventIn = ChangeEvent
