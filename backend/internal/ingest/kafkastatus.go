package ingest

import "time"

// What the server says of the consumer of a Kafka source (ADR-0231): where it is, what it did and how far behind it is. It holds no value of a message and no
// word of a broker, only codes and counts, so that it can be shown to anyone who may read the source.

// The states of a consumer.
const (
	// KafkaConnecting is a consumer that has not read a message since it started, or since it lost its connection.
	KafkaConnecting = "connecting"
	// KafkaReading is a consumer that reads and hands the messages to the stream.
	KafkaReading = "reading"
	// KafkaBufferFull is a consumer that stopped reading because the buffer of the stream is full (ingest_stream_full); it goes on when the buffer has room.
	KafkaBufferFull = "buffer_full"
	// KafkaFailed is a consumer that cannot read and says why in its reason; it tries again with a growing wait.
	KafkaFailed = "failed"
	// KafkaStopped is a source the server does not read: it is disabled.
	KafkaStopped = "stopped"
)

// The reasons a consumer is failed or connecting again. They are codes, and none holds an address, a user name or a word of a broker.
const (
	KafkaReasonSecret       = "secret_unusable"
	KafkaReasonEgress       = "egress_refused"
	KafkaReasonNotListed    = "broker_not_listed"
	KafkaReasonUnreachable  = "unreachable"
	KafkaReasonTLS          = "tls_failed"
	KafkaReasonAuth         = "auth_failed"
	KafkaReasonTopicMissing = "topic_missing"
	KafkaReasonDenied       = "not_authorized"
	KafkaReasonUnknown      = "unknown"
	// KafkaReasonHeld is a source an operator put on hold: its consumer is closed, because a hold stops the use of the secrets of the source.
	KafkaReasonHeld = "held"
	// KafkaReasonStoreFailed is a stream buffer that could not keep the messages (the database).
	KafkaReasonStoreFailed = "buffer_unavailable"
)

// KafkaPartition is where the consumer is in one partition of a topic: the offset of the next message it reads, the end of the partition as the broker last said it
// and the difference (the consumer's lag, in messages). End and Lag are -1 while they are not known.
type KafkaPartition struct {
	Dataset   string
	Topic     string
	Partition int32
	Position  int64
	End       int64
	Lag       int64
}

// KafkaStatus is the consumer of a source as a reader sees it.
type KafkaStatus struct {
	State  string
	Reason string
	Group  string
	// Since is when the consumer began its state.
	Since time.Time
	// Received and Problems are the messages it read and the messages it passed over as problems, since the server started; Committed is the number of
	// commits of positions that the broker took, and CommitFailures those it did not.
	Received, Problems, ConnectFailures, CommitFailures int64
	LastMessageAt                                       time.Time
	// ReadDelay is how long the newest message waited in the topic before it was read, by its time.
	ReadDelay  time.Duration
	Partitions []KafkaPartition
	// RecentProblems are the latest messages that were passed over (a message that is no JSON object, an empty one, one that is too large): where each is and why,
	// and nothing of what it holds.
	RecentProblems []KafkaProblem
}

// KafkaProblem is a message that was passed over: the place of it in its topic and the reason (empty, too_large, not_json, not_object).
type KafkaProblem struct {
	Dataset   string
	Topic     string
	Partition int32
	Offset    int64
	Reason    string
	At        time.Time
}

// Lag is the lag of all the partitions that have one.
func (s KafkaStatus) Lag() int64 {
	var n int64
	for _, p := range s.Partitions {
		if p.Lag > 0 {
			n += p.Lag
		}
	}
	return n
}
