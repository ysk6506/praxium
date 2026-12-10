package ingestsvc_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The entrance of a Kafka source on a real server (ADR-0231). Every helper starts with kfe.

const kfeSourceJSON = `{"id":"src_stm","adapter":"kafka","kafka":{"brokers":["kafka.example.test:9093"],"group":"praxium-stm"},"datasets":[
 {"id":"ds_sv","topic":"infra.servers","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"}]}]}`

const kfeMappingJSON = `{"feeds":[
 {"id":"f_sv","dataset":"ds_sv","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

// [REQ-1332]
// The events of a Kafka consumer go through the same buffer and the same apply as the events of the HTTP entrance, with no push to open in the definition; the
// HTTP entrance is closed for the source (its messages come from the topics only), a run reads nothing of it (ingest_source_stream_only), and the status of its
// consumer is the one the server was given.
func TestKfeTheEventsOfAKafkaSourceTakeTheWayOfTheStream(t *testing.T) {
	e := svcOpen(t)
	src, err := ingest.ParseAdapterSource(strings.NewReader(kfeSourceJSON))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ingest.ParseMapping(strings.NewReader(kfeMappingJSON))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ingest.CompileScale(e.reg, src, m)
	if err != nil {
		t.Fatal(err)
	}
	e.src.mu.Lock()
	e.src.plans = append(e.src.plans, plan)
	e.src.mu.Unlock()
	status := ingest.KafkaStatus{State: ingest.KafkaReading, Group: "praxium-stm", Received: 2}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.KafkaStatus = func(id string) (ingest.KafkaStatus, bool) { return status, id == "src_stm" }
	})
	ev := func(id string) ingest.ChangeEvent {
		return stmEvent("ds_sv", "kafka:infra.servers:0:"+id, stmRec("SV"+id, ""))
	}
	r, err := s.PushBrokerEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{ev("1"), ev("2")})
	if err != nil || r.Accepted != 2 {
		t.Fatalf("the events of the consumer: %+v %v", r, err)
	}
	if r, err := s.PushBrokerEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{ev("2")}); err != nil || r.Duplicate != 1 || r.Accepted != 0 {
		t.Fatalf("a message that is read again is the same event: %+v %v", r, err)
	}
	stbFlush(t, e, s)
	if e.svcHead(e.kg.ID).Rows != 2 {
		t.Fatalf("the events were applied as those of the stream are: %+v", e.svcHead(e.kg.ID))
	}
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{ev("3")}); kernel.CodeOf(err) != ingestsvc.CodePushClosed {
		t.Fatalf("the HTTP entrance takes nothing for a Kafka source: %v", err)
	}
	if _, err := s.Start(e.ctx, "svc", "src_stm", nil); kernel.CodeOf(err) != ingestsvc.CodeSourceStreamOnly {
		t.Fatalf("a run of a Kafka source: %v", err)
	}
	info, err := s.Source(e.ctx, "src_stm")
	if err != nil || info.Kafka == nil || info.Kafka.State != ingest.KafkaReading || info.Kafka.Received != 2 {
		t.Fatalf("the status of the consumer in the source: %+v %v", info.Kafka, err)
	}
}
