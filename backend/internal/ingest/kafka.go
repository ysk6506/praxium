package ingest

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The form of the definition of a Kafka source (ADR-0231): a source that is read from the topics of a message broker by the server. These
// are data and the check of them; nothing here opens a connection. The reader is the package kafkasource.

// The values of a Kafka source. A topic is a dataset, and the message a topic holds is one change of one record (a JSON object), which the stream
// takes in as an event of the dataset (ADR-0227).
const (
	// AdapterKafka is the adapter of a source that is read from a message broker.
	AdapterKafka = "kafka"
	// ReceiveKafka is the receive mode of a dataset that is read from a topic: the server reads it all the time, and a run reads nothing.
	ReceiveKafka = "kafka"

	// KafkaStartEarliest and KafkaStartLatest are where a consumer group with no committed position starts to read.
	KafkaStartEarliest = "earliest"
	KafkaStartLatest   = "latest"

	// The mechanisms of SASL. The TLS of a Kafka connection cannot be turned off.
	SASLPlain       = "plain"
	SASLScramSHA256 = "scram-sha-256"
	SASLScramSHA512 = "scram-sha-512"

	// MaxKafkaBrokers is how many broker addresses a definition may list.
	MaxKafkaBrokers = 16
	// MaxKafkaMessageBytes is the most bytes one message may have; a bigger one is a problem record and is passed over.
	MaxKafkaMessageBytes = 1 << 20
	// DefaultKafkaGroupPrefix is what the group of a source is named after when the definition leaves it out.
	DefaultKafkaGroupPrefix = "praxium-"
)

// Kafka is how a Kafka source is reached and read (ADR-0231). TLS is always on and the certificates of the brokers are verified, by the
// system's authorities or by the CA of the secret that TLS names; there is no field that lowers this. The credentials are secrets, by reference.
type Kafka struct {
	// Brokers are the addresses (host:port) of the brokers the consumer starts from. The consumer connects only to brokers it finds in this
	// list, so the list holds every broker the cluster advertises, and the secrets are opened for these addresses.
	Brokers []string `json:"brokers"`
	// Group is the consumer group, whose committed positions are where the server goes on after a restart. It is praxium- and the id of the source
	// when it is left out.
	Group string `json:"group,omitempty"`
	// Start is where a group that has no committed position starts: earliest (the default) or latest.
	Start string `json:"start,omitempty"`
	// TLS names the CA that signs the certificates of the brokers, when it is not one of the system's.
	TLS *KafkaTLS `json:"tls,omitempty"`
	// SASL is how the consumer signs in; left out, it does not sign in.
	SASL *KafkaSASL `json:"sasl,omitempty"`
}

// KafkaTLS is what a Kafka source says of the certificates of its brokers.
type KafkaTLS struct {
	// CA is the secret (kind certificate, field ca_pem) that holds the certificate authority of the brokers, by reference.
	CA *SecretRef `json:"ca,omitempty"`
}

// KafkaSASL is how a Kafka source signs in: the mechanism and the secret (kind password) that holds the user name and the password.
type KafkaSASL struct {
	Mechanism  string     `json:"mechanism"`
	Credential *SecretRef `json:"credential,omitempty"`
}

// KafkaStarts are where a group with no committed position may start.
func KafkaStarts() []string { return []string{KafkaStartEarliest, KafkaStartLatest} }

// KafkaMechanisms are the mechanisms of SASL a Kafka source may use.
func KafkaMechanisms() []string { return []string{SASLPlain, SASLScramSHA256, SASLScramSHA512} }

// GroupOrDefault is the consumer group of the source.
func (k Kafka) GroupOrDefault(source string) string {
	if k.Group != "" {
		return k.Group
	}
	return DefaultKafkaGroupPrefix + source
}

// StartOrDefault is where a group with no committed position starts.
func (k Kafka) StartOrDefault() string {
	if k.Start != "" {
		return k.Start
	}
	return KafkaStartEarliest
}

var (
	ecAdKafka        = regAdapter("source.kafka.invalid", inv, "The kafka block of a Kafka source is missing, is on a source of another adapter, or has a broker, a group, a start, a CA or a sign-in that is not valid.", "source,field,reason")
	ecAdKafkaDataset = regAdapter("source.dataset.kafka_invalid", inv, "The topic, the receive mode or the deletion of a dataset of a Kafka source is not valid, or a field of a dataset of another adapter is on it.", "source,dataset,field,reason")

	kafkaNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,249}$`)
)

// checkKafkaSource checks the kafka block against the adapter of the source, and what a Kafka source has no use for. It gives the block with its
// defaults.
func (s Source) checkKafkaSource(c *collector) Source {
	bad := func(field, reason string) {
		c.add(ecAdKafka, ptr("kafka", field), Params{"source": s.ID, "field": "kafka." + field, "reason": reason}, "source %s: kafka.%s %s", s.ID, field, reason)
	}
	if s.Adapter != AdapterKafka {
		if s.Kafka != nil {
			c.add(ecAdKafka, ptr("kafka"), Params{"source": s.ID, "field": "kafka", "reason": "is a field of the kafka adapter"}, "source %s: kafka is a field of the kafka adapter, and the source is of the %s adapter", s.ID, s.Adapter)
		}
		return s
	}
	s.checkKafkaUnused(c)
	if s.Kafka == nil {
		c.add(ecAdKafka, ptr("kafka"), Params{"source": s.ID, "field": "kafka", "reason": "is missing"}, "source %s: a kafka source needs its kafka block: the brokers, and the secrets it signs in with", s.ID)
		return s
	}
	k := *s.Kafka
	k.checkBrokers(bad)
	if k.Group != "" && !kafkaNameRe.MatchString(k.Group) {
		bad("group", "is a name of 1 to 249 letters, digits, . _ and -")
	}
	if k.Start != "" && !slices.Contains(KafkaStarts(), k.Start) {
		bad("start", "is earliest or latest")
	}
	k.checkAccess(c, s.ID, bad)
	k.Group, k.Start = k.GroupOrDefault(s.ID), k.StartOrDefault()
	s.Kafka = &k
	return s
}

// checkKafkaUnused refuses the fields a source has for a run, a push or a webhook: the server reads a Kafka source all the time.
func (s Source) checkKafkaUnused(c *collector) {
	for _, f := range []namedSet{{"connection", s.Connection != nil}, {"push", s.Push != nil}, {"schedule", s.Schedule != nil}, {"windows", len(s.Windows) > 0},
		{"webhooks", len(s.Webhooks) > 0}, {"limits", s.Limits != nil}} {
		if f.set {
			c.add(ecAdKafka, ptr(f.name), Params{"source": s.ID, "field": f.name, "reason": "is not a field of the kafka adapter: the server reads a Kafka source all the time"},
				"source %s: %s is not a field of the kafka adapter: the server reads a Kafka source all the time, and a run reads nothing of it", s.ID, f.name)
		}
	}
}

// checkAccess checks the secrets the block names: the CA of the brokers and the sign-in.
func (k Kafka) checkAccess(c *collector, source string, bad func(field, reason string)) {
	if k.TLS != nil && k.TLS.CA != nil {
		if k.TLS.CA.SecretID == "" {
			bad("tls.ca.secret_id", "is missing: name the secret that holds the CA")
		} else {
			c.checkID(ecAdSecretID, ptr("kafka", "tls", "ca", "secret_id"), "secret", k.TLS.CA.SecretID, Params{"source": source, "field": "kafka.tls.ca.secret_id"})
		}
	}
	if k.SASL == nil {
		return
	}
	switch {
	case !slices.Contains(KafkaMechanisms(), k.SASL.Mechanism):
		bad("sasl.mechanism", "is plain, scram-sha-256 or scram-sha-512")
	case k.SASL.Credential == nil || k.SASL.Credential.SecretID == "":
		bad("sasl.credential", "is missing: name the secret that holds the user name and the password")
	default:
		c.checkID(ecAdSecretID, ptr("kafka", "sasl", "credential", "secret_id"), "secret", k.SASL.Credential.SecretID, Params{"source": source, "field": "kafka.sasl.credential.secret_id"})
	}
}

// SplitBroker splits the address of a broker, host:port (the host of an IPv6 address is in brackets), into its host and its port; ok is false for a text that
// is no such address.
func SplitBroker(addr string) (host string, port int, ok bool) {
	i := strings.LastIndex(addr, ":")
	if i <= 0 {
		return "", 0, false
	}
	host = addr[:i]
	if strings.HasPrefix(host, "[") {
		if !strings.HasSuffix(host, "]") {
			return "", 0, false
		}
		host = host[1 : len(host)-1]
	} else if strings.Contains(host, ":") {
		return "", 0, false
	}
	n, err := strconv.Atoi(addr[i+1:])
	if err != nil || host == "" || n < 1 || n > 65535 {
		return "", 0, false
	}
	return host, n, true
}

func (k Kafka) checkBrokers(bad func(field, reason string)) {
	if len(k.Brokers) == 0 || len(k.Brokers) > MaxKafkaBrokers {
		bad("brokers", "lists one to "+strconv.Itoa(MaxKafkaBrokers)+" addresses (host:port)")
		return
	}
	seen := map[string]bool{}
	for i, b := range k.Brokers {
		host, _, ok := SplitBroker(b)
		switch {
		case !ok:
			bad("brokers/"+strconv.Itoa(i), "is not an address of the form host:port with a port from 1 to 65535")
		case hostProblem(host) != "":
			bad("brokers/"+strconv.Itoa(i), "has a host that "+hostProblem(host))
		case seen[strings.ToLower(b)]:
			bad("brokers/"+strconv.Itoa(i), "is listed twice")
		default:
			seen[strings.ToLower(b)] = true
		}
	}
}

// checkKafkaDataset checks what a dataset says of the topic it is read from, and tells the fields of the kafka adapter on a dataset of another.
func (d Dataset) checkKafkaDataset(c *collector, source, adapter, at string) {
	bad := func(field, reason string) {
		c.add(ecAdKafkaDataset, at+ptr(field), Params{"source": source, "dataset": d.ID, "field": field, "reason": reason},
			"source %s, dataset %s: %s %s", source, d.ID, field, reason)
	}
	if adapter != AdapterKafka {
		if d.Topic != "" {
			bad("topic", "is a field of a dataset of the kafka adapter")
		}
		if d.ReceiveMode == ReceiveKafka {
			bad("receive_mode", "kafka is the receive mode of a dataset of the kafka adapter")
		}
		return
	}
	switch {
	case d.Topic == "":
		bad("topic", "is missing: name the topic the dataset is read from")
	case d.Topic == "." || d.Topic == ".." || !kafkaNameRe.MatchString(d.Topic):
		bad("topic", "is a name of 1 to 249 letters, digits, . _ and -")
	}
	if d.ReceiveMode != ReceiveKafka {
		bad("receive_mode", "of a dataset of the kafka adapter is kafka")
	}
	if d.Deletion != DeletionNone {
		bad("deletion", "of a dataset of the kafka adapter is none: a message says what changed and a stream closes nothing")
	}
	if d.Parser != "" {
		bad("parser", "is not a field of a dataset of the kafka adapter: the message is a JSON object already")
	}
}

// checkKafkaTopics tells a topic that two datasets of the source are read from.
func (s Source) checkKafkaTopics(c *collector) {
	if s.Adapter != AdapterKafka {
		return
	}
	first := map[string]string{}
	for i, d := range s.Datasets {
		if d.Topic == "" {
			continue
		}
		if other, dup := first[d.Topic]; dup {
			c.add(ecAdKafkaDataset, ptr("datasets", i, "topic"), Params{"source": s.ID, "dataset": d.ID, "field": "topic", "reason": "is the topic of dataset " + other + ", too: a topic is one dataset"},
				"source %s, dataset %s: topic is the topic of dataset %s, too: a topic is one dataset", s.ID, d.ID, other)
			continue
		}
		first[d.Topic] = d.ID
	}
}

// KafkaDatasets are the datasets of the source that are read from a topic, by topic.
func (s Source) KafkaDatasets() map[string]Dataset {
	out := map[string]Dataset{}
	if s.Adapter != AdapterKafka {
		return out
	}
	for _, d := range s.Datasets {
		if d.Topic != "" {
			out[d.Topic] = d
		}
	}
	return out
}
