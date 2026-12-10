package observe

// The checks of the consumer of a Kafka source (ADR-0231). A source of the kafka adapter has no run, so the runs say nothing of it; these say what the consumer is
// now. A consumer that is failed or cut off is failing; one that cannot keep up or has stopped for a full buffer is degraded. The names are closed.
const (
	CheckKafkaUnreachable   = "kafka_unreachable"
	CheckKafkaAuthFailed    = "kafka_auth_failed"
	CheckKafkaTLSFailed     = "kafka_tls_failed"
	CheckKafkaMisconfigured = "kafka_misconfigured"
	CheckKafkaBufferFull    = "kafka_buffer_full"
	CheckKafkaLagHigh       = "kafka_lag_high"
)

// KafkaLagLimit is how many messages the group may be behind before the consumer is degraded (an assumption, defaults.md).
const KafkaLagLimit = 50_000

// KafkaChecks are the checks a consumer makes, from its state (connecting, reading, buffer_full, failed, stopped), the reason it gives and the messages it is
// behind. It gives none for a consumer that is well.
func KafkaChecks(state, reason string, lag int64) []Check {
	var out []Check
	if reason != "" && (state == "failed" || state == "connecting") {
		name := CheckKafkaUnreachable
		switch reason {
		case "auth_failed":
			name = CheckKafkaAuthFailed
		case "tls_failed":
			name = CheckKafkaTLSFailed
		case "secret_unusable", "egress_refused", "broker_not_listed", "topic_missing", "not_authorized":
			name = CheckKafkaMisconfigured
		}
		st := Failing
		if state == "connecting" {
			st = Degraded
		}
		out = append(out, Check{Name: name, State: st, Observed: 1})
	}
	if state == "buffer_full" {
		out = append(out, Check{Name: CheckKafkaBufferFull, State: Degraded, Observed: 1})
	}
	if lag > KafkaLagLimit {
		out = append(out, Check{Name: CheckKafkaLagHigh, State: Degraded, Observed: float64(lag), Threshold: KafkaLagLimit})
	}
	return out
}
