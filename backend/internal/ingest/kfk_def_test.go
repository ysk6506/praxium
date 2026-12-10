package ingest

import (
	"errors"
	"strings"
	"testing"
)

const kfkDoc = `{"id":"bus","adapter":"kafka",
"kafka":{"brokers":["kafka-1.example.test:9093","kafka-2.example.test:9093"],"group":"praxium-bus","start":"latest",
 "tls":{"ca":{"secret_id":"bus_ca"}},"sasl":{"mechanism":"scram-sha-256","credential":{"secret_id":"bus_cred"}}},
"datasets":[{"id":"power","topic":"infra.power","natural_key":["id"],"columns":[{"name":"id"},{"name":"watts"}]}]}`

func kfkParse(t *testing.T, doc string) (Source, error) {
	t.Helper()
	return ParseAdapterSource(strings.NewReader(doc))
}

// kfkCodes gives the codes of the problems of a definition that does not pass.
func kfkCodes(err error) []string {
	var de *DefinitionErrors
	if !errors.As(err, &de) {
		return nil
	}
	var out []string
	for _, e := range de.List {
		out = append(out, e.Code)
	}
	return out
}

// [REQ-1331] A Kafka source is a source of the adapter kafka: the brokers, the group, where it starts, the CA and the sign-in as secrets by reference; a topic is a dataset
// that is received as kafka, deletes nothing, and has no parser (the message is a JSON object already). The defaults are filled in.
func TestAKafkaSourceIsReadWithItsDefaults(t *testing.T) {
	src, err := kfkParse(t, kfkDoc)
	if err != nil {
		t.Fatal(err)
	}
	d := src.Datasets[0]
	if src.Kafka.Group != "praxium-bus" || src.Kafka.Start != KafkaStartLatest || d.Topic != "infra.power" || d.ReceiveMode != ReceiveKafka || d.Deletion != DeletionNone {
		t.Errorf("source %+v dataset %+v", src.Kafka, d)
	}
	lean := `{"id":"bus","adapter":"kafka","kafka":{"brokers":["kafka.example.test:9093"]},"datasets":[{"id":"power","topic":"p","natural_key":["id"],"columns":[{"name":"id"}]}]}`
	src, err = kfkParse(t, lean)
	if err != nil {
		t.Fatal(err)
	}
	if src.Kafka.Group != "praxium-bus" || src.Kafka.Start != KafkaStartEarliest || src.Kafka.TLS != nil || src.Kafka.SASL != nil {
		t.Errorf("defaults: %+v", src.Kafka)
	}
	if got := src.KafkaDatasets(); len(got) != 1 || got["p"].ID != "power" {
		t.Errorf("topics: %v", got)
	}
}

// [REQ-1331] What a definition of a Kafka source may not say is told: TLS cannot be turned off (there is no such field, so the document that has one is refused as one with
// a field it does not know), and a Kafka source has no connection, push, schedule, windows or run to read by.
func TestAKafkaSourceRefusesWhatItCannotHave(t *testing.T) {
	swap := func(from, to string) string { return adpSwap(t, kfkDoc, from, to) }
	cases := []struct {
		name, doc, code string
	}{
		{"no kafka block", `{"id":"bus","adapter":"kafka","datasets":[{"id":"p","topic":"p","natural_key":["id"],"columns":[{"name":"id"}]}]}`, "source.kafka.invalid"},
		{"kafka on another adapter", adpSwap(t, adpFile, `"datasets"`, `"kafka":{"brokers":["k.example.test:9093"]},"datasets"`), "source.kafka.invalid"},
		{"no brokers", swap(`"brokers":["kafka-1.example.test:9093","kafka-2.example.test:9093"]`, `"brokers":[]`), "source.kafka.invalid"},
		{"a broker with no port", swap(`kafka-1.example.test:9093`, `kafka-1.example.test`), "source.kafka.invalid"},
		{"a broker listed twice", swap(`kafka-2.example.test:9093`, `kafka-1.example.test:9093`), "source.kafka.invalid"},
		{"a bad start", swap(`"latest"`, `"yesterday"`), "source.kafka.invalid"},
		{"a bad group", swap(`praxium-bus`, `a group`), "source.kafka.invalid"},
		{"a bad mechanism", swap(`scram-sha-256`, `gssapi`), "source.kafka.invalid"},
		{"sasl with no credential", swap(`,"credential":{"secret_id":"bus_cred"}`, ``), "source.kafka.invalid"},
		{"a bad secret id", swap(`bus_ca`, `Bad CA`), "source.credential.secret_id_invalid"},
		{"a connection", swap(`"kafka":`, `"connection":{"host":"h.example.test"},"kafka":`), "source.kafka.invalid"},
		{"a schedule", swap(`"kafka":`, `"schedule":{"every":"1h"},"kafka":`), "source.kafka.invalid"},
		{"a push", swap(`"kafka":`, `"push":{"enabled":true},"kafka":`), "source.kafka.invalid"},
		{"a topic that is no name", swap(`infra.power`, `infra power`), "source.dataset.kafka_invalid"},
		{"no topic", swap(`"topic":"infra.power",`, ``), "source.dataset.kafka_invalid"},
		{"deletion absent_in_full", swap(`"topic":"infra.power",`, `"topic":"infra.power","deletion":"absent_in_full",`), "source.dataset.kafka_invalid"},
		{"a parser", swap(`"topic":"infra.power",`, `"topic":"infra.power","parser":"csv",`), "source.dataset.kafka_invalid"},
		{"snapshot", swap(`"topic":"infra.power",`, `"topic":"infra.power","receive_mode":"snapshot",`), "source.dataset.kafka_invalid"},
		{"a request", swap(`"topic":"infra.power",`, `"topic":"infra.power","request":{"path":"/a"},`), "source.dataset.field_not_for_adapter"},
		{"a topic on an http dataset", adpSwap(t, adpHTTP, `"natural_key":["serial"]`, `"topic":"t","natural_key":["serial"]`), "source.dataset.kafka_invalid"},
		{"kafka as the mode of a file dataset", adpSwap(t, adpFile, `"parser":"csv"`, `"parser":"csv","receive_mode":"kafka"`), "source.dataset.kafka_invalid"},
	}
	for _, c := range cases {
		_, err := kfkParse(t, c.doc)
		if err == nil || !contains(kfkCodes(err), c.code) {
			t.Errorf("%s: the codes are %v, want %s (%v)", c.name, kfkCodes(err), c.code, err)
		}
	}
	_, err := kfkParse(t, adpSwap(t, kfkDoc, `"tls":{"ca":{"secret_id":"bus_ca"}}`, `"tls":{"ca":{"secret_id":"bus_ca"},"verify":false}`))
	if err == nil {
		t.Error("a field that turns the verification off is accepted")
	}
	two := adpSwap(t, kfkDoc, `"datasets":[`, `"datasets":[{"id":"again","topic":"infra.power","natural_key":["id"],"columns":[{"name":"id"}]},`)
	if _, err := kfkParse(t, two); err == nil || !contains(kfkCodes(err), "source.dataset.kafka_invalid") {
		t.Errorf("a topic of two datasets: %v", kfkCodes(err))
	}
}

// [REQ-1331] The catalog of the receive modes and the adapters name kafka.
func TestTheCatalogsNameKafka(t *testing.T) {
	found := false
	for _, m := range ReceiveModeCatalog() {
		found = found || m.ID == ReceiveKafka
	}
	if !found || !contains(AdapterIDs(), AdapterKafka) {
		t.Errorf("receive modes %v, adapters %v", ReceiveModeCatalog(), AdapterIDs())
	}
}
