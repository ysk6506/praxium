package observe_test

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/observe"
)

// [REQ-1340]
// A minute of a Kafka consumer leaves a point for the lag of each dataset it looked at, the problem messages (only those that were), the longest a message waited
// and the connections that failed (only when there were), with no run and the start of the minute as the window; a name that is not a safe id leaves nothing.
func TestOkfAMinuteOfAKafkaConsumerLeavesPoints(t *testing.T) {
	minute := time.Date(2030, 1, 1, 10, 7, 0, 0, time.UTC)
	got := observe.FromKafka(observe.KafkaFacts{KG: "kg_main", Source: "src_bus", Minute: minute, Lag: map[string]int64{"ds_power": 120, "ds_state": 0},
		Problems: map[string]int{"ds_power": 2}, ReadDelay: 1500 * time.Millisecond, ConnectFailures: 3})
	by := map[string]float64{}
	for _, s := range got {
		if s.KG != "kg_main" || s.Window != observe.WindowRun || !s.At.Equal(minute) {
			t.Errorf("a point that is not at the start of the minute: %+v", s)
		}
		by[s.Metric+"/"+s.ID] = s.Value
	}
	want := map[string]float64{
		observe.MKafkaLag + "/src_bus/ds_power": 120, observe.MKafkaLag + "/src_bus/ds_state": 0, observe.MKafkaProblems + "/src_bus/ds_power": 2,
		observe.MKafkaReadDelay + "/src_bus": 1.5, observe.MKafkaConnectFailures + "/src_bus": 3,
	}
	if len(by) != len(want) {
		t.Errorf("the points are %v", by)
	}
	for k, v := range want {
		if got, ok := by[k]; !ok || got != v {
			t.Errorf("%s: %v %v, want %v", k, got, ok, v)
		}
	}
	if quiet := observe.FromKafka(observe.KafkaFacts{KG: "kg_main", Source: "src_bus", Minute: minute}); len(quiet) != 0 {
		t.Errorf("a minute with nothing leaves points: %+v", quiet)
	}
	if bad := observe.FromKafka(observe.KafkaFacts{KG: "kg_main", Source: "bad id", Minute: minute, ConnectFailures: 1}); len(bad) != 0 {
		t.Errorf("a name that is not safe leaves points: %+v", bad)
	}
}

// [REQ-1340]
// The checks of a consumer: a reason of a failed one gives the check of that kind, failing (degraded while it is only connecting again); a full buffer and a lag
// over the limit are degraded; a consumer that is well gives none.
func TestOkfTheChecksOfAKafkaConsumer(t *testing.T) {
	cases := []struct {
		state, reason string
		lag           int64
		want          string
		wantState     string
	}{
		{"failed", "auth_failed", 0, observe.CheckKafkaAuthFailed, observe.Failing},
		{"failed", "tls_failed", 0, observe.CheckKafkaTLSFailed, observe.Failing},
		{"failed", "unreachable", 0, observe.CheckKafkaUnreachable, observe.Failing},
		{"connecting", "unreachable", 0, observe.CheckKafkaUnreachable, observe.Degraded},
		{"failed", "secret_unusable", 0, observe.CheckKafkaMisconfigured, observe.Failing},
		{"failed", "broker_not_listed", 0, observe.CheckKafkaMisconfigured, observe.Failing},
		{"buffer_full", "", 0, observe.CheckKafkaBufferFull, observe.Degraded},
		{"reading", "", observe.KafkaLagLimit + 1, observe.CheckKafkaLagHigh, observe.Degraded},
	}
	for _, c := range cases {
		got := observe.KafkaChecks(c.state, c.reason, c.lag)
		if len(got) != 1 || got[0].Name != c.want || got[0].State != c.wantState {
			t.Errorf("%s %s lag %d: %+v", c.state, c.reason, c.lag, got)
		}
	}
	for _, well := range [][]observe.Check{observe.KafkaChecks("reading", "", 10), observe.KafkaChecks("connecting", "", 0), observe.KafkaChecks("stopped", "held", 0)} {
		if len(well) != 0 {
			t.Errorf("a consumer that is well gives checks: %+v", well)
		}
	}
}
