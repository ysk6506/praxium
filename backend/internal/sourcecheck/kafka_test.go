package sourcecheck

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"github.com/twmb/franz-go/pkg/sasl/scram"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kafkasource"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// These tests read a Kafka source against kfake, a broker written in Go that speaks the protocol (ADR-0231): the broker has TLS and a sign-in, the consumer
// goes through the egress dialer and the secrets service of the server, and the stream buffer is a fake that keeps events by id as the real one does.

const (
	kfkUser  = "kfk-user-7"
	kfkPass  = "kfk-pass-Zq81x"
	kfkTopic = "infra.power"
	kfkGroup = "praxium-bus"
	kfkSrc   = "src_bus"
)

// kfkSink is the buffer of the stream as the consumer sees it: it keeps an event once by its id, and it can answer that it is full or that it cannot keep.
type kfkSink struct {
	mu     sync.Mutex
	events map[string]ingest.ChangeEvent
	pushes int
	full   bool
	broken bool
}

func (s *kfkSink) Push(_ context.Context, source string, evs []ingest.ChangeEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pushes++
	if source != kfkSrc {
		return errors.New("a source that is not the test's")
	}
	if s.full {
		return &kafkasource.FullError{RetryAfter: 50 * time.Millisecond}
	}
	if s.broken {
		return errors.New("the database is down")
	}
	for _, e := range evs {
		s.events[e.ID] = e
	}
	return nil
}

func (s *kfkSink) set(full, broken bool) {
	s.mu.Lock()
	s.full, s.broken = full, broken
	s.mu.Unlock()
}

func (s *kfkSink) ids() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.events))
	for id := range s.events {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (s *kfkSink) pushCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pushes
}

// kfkRig is a broker with TLS and a sign-in, the secrets and the dialer of a server.
type kfkRig struct {
	t       *testing.T
	cluster *kfake.Cluster
	addr    string
	host    string
	port    int
	ca      string
	svc     *secrets.Service
	dialer  *egress.Dialer
	logs    *bytes.Buffer
	logMu   sync.Mutex
}

type kfkOpts struct {
	plain      bool // no TLS on the broker
	partitions int32
}

func newKfkRig(t *testing.T, o kfkOpts) *kfkRig {
	t.Helper()
	cert, ca := scCert(t, 41, nil, true)
	parts := o.partitions
	if parts == 0 {
		parts = 1
	}
	opts := []kfake.Opt{kfake.NumBrokers(1), kfake.SeedTopics(parts, kfkTopic), kfake.EnableSASL(), kfake.Superuser("SCRAM-SHA-256", kfkUser, kfkPass)}
	if !o.plain {
		opts = append(opts, kfake.TLS(&tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}))
	}
	cl, err := kfake.NewCluster(opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cl.Close)
	addrs := cl.ListenAddrs()
	if len(addrs) != 1 {
		t.Fatalf("the broker listens on %v", addrs)
	}
	host, port, ok := strings.Cut(addrs[0], ":")
	if !ok {
		t.Fatalf("the address %q", addrs[0])
	}
	var n int
	if _, err := fmt.Sscanf(port, "%d", &n); err != nil {
		t.Fatal(err)
	}
	svc, err := secrets.New(secrets.Config{Store: secrets.NewMemoryStore(), Keys: secrets.StaticKey(secrets.GenerateMasterKey(kernel.NewSeededBytes(5))), Clock: kernel.NewManualClock(scEpoch), Bytes: kernel.NewSeededBytes(6)})
	if err != nil {
		t.Fatal(err)
	}
	d, err := egress.New(egress.Config{Policy: egress.Policy{}})
	if err != nil {
		t.Fatal(err)
	}
	r := &kfkRig{t: t, cluster: cl, addr: addrs[0], host: host, port: n, ca: ca, svc: svc, dialer: d, logs: &bytes.Buffer{}}
	r.secret("bus_ca", secrets.KindCertificate, map[string]string{"ca_pem": ca})
	r.secret("bus_cred", secrets.KindPassword, map[string]string{"username": kfkUser, "password": kfkPass})
	return r
}

func (r *kfkRig) secret(id string, kind secrets.Kind, fields map[string]string) {
	r.t.Helper()
	_, err := r.svc.Create(scCtx, secrets.CreateInput{ID: id, Kind: kind, Fields: secrets.NewFields(fields), Scope: []string{kfkSrc}, AllowedHosts: []secrets.Address{{Host: r.host, Port: r.port}}})
	if err != nil {
		r.t.Fatalf("the secret %s: %v", id, err)
	}
}

// source is the definition of the source that reads the broker; the parts are the pieces of the kafka block.
func (r *kfkRig) source(kafkaExtra string) ingest.Source {
	r.t.Helper()
	doc := fmt.Sprintf(`{"id":%q,"adapter":"kafka","kafka":{"brokers":[%q],"group":%q,"start":"earliest"%s},
"datasets":[{"id":"power","topic":%q,"natural_key":["id"],"columns":[{"name":"id"},{"name":"watts"}]}]}`,
		kfkSrc, r.addr, kfkGroup, kafkaExtra, kfkTopic)
	src, err := ingest.ParseAdapterSource(strings.NewReader(doc))
	if err != nil {
		r.t.Fatalf("the definition: %v", err)
	}
	return src
}

const kfkSecure = `,"tls":{"ca":{"secret_id":"bus_ca"}},"sasl":{"mechanism":"scram-sha-256","credential":{"secret_id":"bus_cred"}}`

// start runs a manager over the sources, with short waits so that the tests are quick, and ends it with the test.
func (r *kfkRig) start(sink *kfkSink, sources func() []ingest.Source) *kafkasource.Manager {
	r.t.Helper()
	log := slog.New(slog.NewTextHandler(&lockedWriter{mu: &r.logMu, w: r.logs}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	m := kafkasource.New(kafkasource.Config{
		Sources: func(context.Context) ([]ingest.Source, error) { return sources(), nil },
		Sink:    sink, Secrets: r.svc.Opener(),
		Dialer: func(context.Context) (*egress.Dialer, error) { return r.dialer, nil },
		Log:    log, Reconcile: 50 * time.Millisecond, Poll: 100 * time.Millisecond, LagEvery: 100 * time.Millisecond,
		BackoffMin: 30 * time.Millisecond, BackoffMax: 150 * time.Millisecond,
	})
	m.Start(scCtx)
	var once sync.Once
	closeIt := func() { once.Do(m.Close) }
	r.t.Cleanup(closeIt)
	return m
}

type lockedWriter struct {
	mu *sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (r *kfkRig) logText() string {
	r.logMu.Lock()
	defer r.logMu.Unlock()
	return r.logs.String()
}

// client is a client of the test itself, with the same TLS and sign-in as the broker asks.
func (r *kfkRig) client(extra ...kgo.Opt) *kgo.Client {
	r.t.Helper()
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(r.ca))
	opts := append([]kgo.Opt{kgo.SeedBrokers(r.addr), kgo.DialTLSConfig(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}),
		kgo.SASL(scram.Auth{User: kfkUser, Pass: kfkPass}.AsSha256Mechanism()), kgo.RecordPartitioner(kgo.ManualPartitioner())}, extra...)
	cl, err := kgo.NewClient(opts...)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(cl.Close)
	return cl
}

// produce writes messages to a partition, in order.
func (r *kfkRig) produce(part int32, values ...string) {
	r.t.Helper()
	var recs []*kgo.Record
	for _, v := range values {
		var val []byte
		if v != "" {
			val = []byte(v)
		}
		recs = append(recs, &kgo.Record{Topic: kfkTopic, Partition: part, Value: val})
	}
	if err := r.client().ProduceSync(scCtx, recs...).FirstErr(); err != nil {
		r.t.Fatalf("produce: %v", err)
	}
}

func kfkJSON(i int) string { return fmt.Sprintf(`{"id":"r%d","watts":%d}`, i, 100+i) }

// committed is the offset the group has committed for a partition, or -1 when it has none.
func (r *kfkRig) committed(part int32) int64 {
	r.t.Helper()
	req := kmsg.NewPtrOffsetFetchRequest()
	req.Group = kfkGroup
	rt := kmsg.NewOffsetFetchRequestTopic()
	rt.Topic = kfkTopic
	rt.Partitions = []int32{part}
	req.Topics = append(req.Topics, rt)
	g := kmsg.NewOffsetFetchRequestGroup()
	g.Group = kfkGroup
	gt := kmsg.NewOffsetFetchRequestGroupTopic()
	gt.Topic = kfkTopic
	gt.Partitions = []int32{part}
	g.Topics = append(g.Topics, gt)
	req.Groups = append(req.Groups, g)
	resp, err := req.RequestWith(scCtx, r.client())
	if err != nil {
		r.t.Fatalf("offset fetch: %v", err)
	}
	for _, t := range resp.Topics {
		for _, p := range t.Partitions {
			if p.Partition == part {
				return p.Offset
			}
		}
	}
	for _, g := range resp.Groups {
		for _, t := range g.Topics {
			for _, p := range t.Partitions {
				if p.Partition == part {
					return p.Offset
				}
			}
		}
	}
	return -1
}

func kfkEventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for range 800 {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("not within 20 seconds: %s", what)
}

func kfkIDs(part int32, from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, kafkasource.EventID(kfkTopic, part, int64(i)))
	}
	sort.Strings(out)
	return out
}

func kfkState(m *kafkasource.Manager) (ingest.KafkaStatus, bool) { return m.Status(kfkSrc) }

func kfkIs(m *kafkasource.Manager, state, reason string) bool {
	st, ok := kfkState(m)
	return ok && st.State == state && st.Reason == reason
}

// [REQ-1332]
// The messages of a topic become events of the stream: one for each, with the id made of the topic, the partition and the offset, the record the message holds
// and the time the broker stored it. The status says where the consumer is in each partition and how far behind it is.
func TestKafkaMessagesBecomeEventsAndTheStatusSaysWhereTheConsumerIs(t *testing.T) {
	r := newKfkRig(t, kfkOpts{partitions: 2})
	r.produce(0, kfkJSON(0), kfkJSON(1), kfkJSON(2))
	r.produce(1, kfkJSON(3), kfkJSON(4))
	sink := &kfkSink{events: map[string]ingest.ChangeEvent{}}
	src := r.source(kfkSecure)
	m := r.start(sink, func() []ingest.Source { return []ingest.Source{src} })
	want := append(kfkIDs(0, 0, 3), kfkIDs(1, 0, 2)...)
	sort.Strings(want)
	kfkEventually(t, "the five events", func() bool { return strings.Join(sink.ids(), ",") == strings.Join(want, ",") })
	ev := sink.events[kafkasource.EventID(kfkTopic, 0, 1)]
	if ev.Dataset != "power" || ev.Record["id"] != "r1" || ev.Observed.IsZero() {
		t.Errorf("the event of the second message of partition 0: %+v", ev)
	}
	kfkEventually(t, "the status in step with the topic", func() bool {
		st, ok := kfkState(m)
		if !ok || st.State != ingest.KafkaReading || st.Received != 5 || len(st.Partitions) != 2 || st.Group != kfkGroup {
			return false
		}
		for _, p := range st.Partitions {
			if p.Dataset != "power" || p.Topic != kfkTopic || p.Lag != 0 || p.End != p.Position || p.End < 2 {
				return false
			}
		}
		return st.Lag() == 0
	})
	if ids := m.Sources(); len(ids) != 1 || ids[0] != kfkSrc {
		t.Errorf("the sources that have a consumer: %v", ids)
	}
}

// [REQ-1333]
// A consumer that is started again goes on where the group committed: what it kept is not read again, and what came while it was away is read. The position is
// committed only after the events are kept, so that no message is lost.
func TestKafkaAConsumerThatRestartsGoesOnWhereTheGroupCommitted(t *testing.T) {
	r := newKfkRig(t, kfkOpts{})
	r.produce(0, kfkJSON(0), kfkJSON(1), kfkJSON(2))
	src := r.source(kfkSecure)
	first := &kfkSink{events: map[string]ingest.ChangeEvent{}}
	m := r.start(first, func() []ingest.Source { return []ingest.Source{src} })
	kfkEventually(t, "the first three events", func() bool { return len(first.ids()) == 3 })
	kfkEventually(t, "their commit", func() bool { return r.committed(0) == 3 })
	m.Close()
	r.produce(0, kfkJSON(3), kfkJSON(4))
	second := &kfkSink{events: map[string]ingest.ChangeEvent{}}
	r.start(second, func() []ingest.Source { return []ingest.Source{src} })
	kfkEventually(t, "the two that came while it was away", func() bool { return len(second.ids()) == 2 })
	// a partition is read in order: once a message produced now is kept and committed, whatever the consumer was going to read before it has been read
	r.produce(0, kfkJSON(5))
	kfkEventually(t, "the commit past the message produced last", func() bool { return r.committed(0) == 6 })
	if got, want := strings.Join(second.ids(), ","), strings.Join(kfkIDs(0, 3, 6), ","); got != want {
		t.Errorf("after the restart the consumer read %s, want %s (no message twice, none lost)", got, want)
	}
}

// [REQ-1333]
// A position is committed only after the stream has kept the events: while the buffer cannot keep them (the database is down), the group commits nothing and the
// batch is sent again, and when it can, every message is kept once and the position moves.
func TestKafkaThePositionIsCommittedOnlyAfterTheEventsAreKept(t *testing.T) {
	r := newKfkRig(t, kfkOpts{})
	sink := &kfkSink{events: map[string]ingest.ChangeEvent{}}
	sink.set(false, true)
	r.produce(0, kfkJSON(0), kfkJSON(1), kfkJSON(2))
	src := r.source(kfkSecure)
	m := r.start(sink, func() []ingest.Source { return []ingest.Source{src} })
	kfkEventually(t, "the consumer tries to keep them", func() bool { return sink.pushCount() >= 2 })
	if len(sink.ids()) != 0 || r.committed(0) >= 0 {
		t.Fatalf("while nothing is kept, %d events are kept and the committed offset is %d", len(sink.ids()), r.committed(0))
	}
	if !kfkIs(m, ingest.KafkaFailed, ingest.KafkaReasonStoreFailed) {
		st, _ := kfkState(m)
		t.Errorf("the status of a consumer whose buffer cannot keep: %s %s", st.State, st.Reason)
	}
	sink.set(false, false)
	kfkEventually(t, "the three events and their commit", func() bool { return len(sink.ids()) == 3 && r.committed(0) == 3 })
	if got, want := strings.Join(sink.ids(), ","), strings.Join(kfkIDs(0, 0, 3), ","); got != want {
		t.Errorf("kept %s, want %s", got, want)
	}
}

// [REQ-1334]
// A buffer that is full (ingest_stream_full) stops the reading and commits nothing; the status says so and shows the lag; when it has room the consumer goes on
// and no message is lost.
func TestKafkaAFullBufferStopsTheReadingAndItGoesOnWhenThereIsRoom(t *testing.T) {
	r := newKfkRig(t, kfkOpts{})
	sink := &kfkSink{events: map[string]ingest.ChangeEvent{}}
	src := r.source(kfkSecure)
	m := r.start(sink, func() []ingest.Source { return []ingest.Source{src} })
	r.produce(0, kfkJSON(0), kfkJSON(1))
	kfkEventually(t, "the first two", func() bool { return len(sink.ids()) == 2 && r.committed(0) == 2 })
	sink.set(true, false)
	r.produce(0, kfkJSON(2), kfkJSON(3), kfkJSON(4))
	kfkEventually(t, "the consumer says the buffer is full", func() bool { return kfkIs(m, ingest.KafkaBufferFull, "") })
	kfkEventually(t, "the lag of the three that wait", func() bool {
		st, _ := kfkState(m)
		return st.Lag() == 3
	})
	// the consumer keeps trying the events the full buffer does not take, however often it is refused: ten more tries, or a position that moved
	tried := sink.pushCount()
	kfkEventually(t, "ten more tries of the full buffer", func() bool { return sink.pushCount() >= tried+10 || r.committed(0) != 2 })
	if len(sink.ids()) != 2 || r.committed(0) != 2 {
		t.Errorf("while the buffer is full %d events are kept and the committed offset is %d", len(sink.ids()), r.committed(0))
	}
	sink.set(false, false)
	kfkEventually(t, "all five and the state reading", func() bool {
		return len(sink.ids()) == 5 && r.committed(0) == 5 && kfkIs(m, ingest.KafkaReading, "")
	})
	if got, want := strings.Join(sink.ids(), ","), strings.Join(kfkIDs(0, 0, 5), ","); got != want {
		t.Errorf("kept %s, want %s", got, want)
	}
}

// [REQ-1335]
// A message that is no JSON object (empty, not JSON, a list, null) is a problem record: it is passed over and counted, the status lists where it is and why and
// never what it holds, the messages around it are kept, and the position goes past it.
func TestKafkaABadMessageIsAProblemAndTheOthersAreKept(t *testing.T) {
	r := newKfkRig(t, kfkOpts{})
	secretLooking := `not json: ` + kfkPass
	r.produce(0, kfkJSON(0), "", secretLooking, `[1,2]`, `null`, kfkJSON(5))
	sink := &kfkSink{events: map[string]ingest.ChangeEvent{}}
	src := r.source(kfkSecure)
	m := r.start(sink, func() []ingest.Source { return []ingest.Source{src} })
	kfkEventually(t, "two events and four problems", func() bool {
		st, _ := kfkState(m)
		return len(sink.ids()) == 2 && st.Problems == 4 && r.committed(0) == 6
	})
	if got, want := strings.Join(sink.ids(), ","), strings.Join([]string{kafkasource.EventID(kfkTopic, 0, 0), kafkasource.EventID(kfkTopic, 0, 5)}, ","); got != want {
		t.Errorf("kept %s, want %s", got, want)
	}
	st, _ := kfkState(m)
	var reasons []string
	for _, p := range st.RecentProblems {
		reasons = append(reasons, fmt.Sprintf("%d:%s", p.Offset, p.Reason))
		if p.Dataset != "power" || p.Topic != kfkTopic {
			t.Errorf("the problem %+v", p)
		}
	}
	if got := strings.Join(reasons, ","); got != "1:empty,2:not_json,3:not_json,4:not_object" {
		t.Errorf("the problems are %s", got)
	}
	if strings.Contains(fmt.Sprintf("%+v", st), kfkPass) || strings.Contains(r.logText(), kfkPass) {
		t.Error("the content of a message is in the status or the logs")
	}
}

// [REQ-1336]
// A consumer that cannot sign in says auth_failed and keeps nothing, and tries again with a wait; no value of a secret, user name or certificate is in the status,
// the logs or any error it gives.
func TestKafkaAWrongPasswordIsAuthFailedAndNothingIsExposed(t *testing.T) {
	r := newKfkRig(t, kfkOpts{})
	r.secret("bad_cred", secrets.KindPassword, map[string]string{"username": kfkUser, "password": "wrong-Pw-4471"})
	r.produce(0, kfkJSON(0))
	sink := &kfkSink{events: map[string]ingest.ChangeEvent{}}
	src := r.source(strings.Replace(kfkSecure, "bus_cred", "bad_cred", 1))
	m := r.start(sink, func() []ingest.Source { return []ingest.Source{src} })
	kfkEventually(t, "auth_failed and a try after it", func() bool {
		st, _ := kfkState(m)
		return kfkIs(m, ingest.KafkaFailed, ingest.KafkaReasonAuth) && st.ConnectFailures >= 2
	})
	if len(sink.ids()) != 0 || sink.pushCount() != 0 {
		t.Errorf("a consumer that cannot sign in kept %d events", len(sink.ids()))
	}
	st, _ := kfkState(m)
	if st.ConnectFailures == 0 {
		t.Errorf("the failed connections were not counted: %+v", st)
	}
	all := fmt.Sprintf("%+v", st) + r.logText()
	for _, secret := range []string{"wrong-Pw-4471", kfkUser, kfkPass, "BEGIN CERTIFICATE", r.addr} {
		if strings.Contains(all, secret) {
			t.Errorf("%q is in the status or the logs: %s", secret, all)
		}
	}
}

// [REQ-1337]
// The connection to a broker is TLS and always verified: a certificate that the CA of the source does not vouch for, and a broker that does not speak TLS, are
// tls_failed, and nothing is sent to them (no sign-in, no message).
func TestKafkaTLSIsRequiredAndVerified(t *testing.T) {
	t.Run("a certificate of another authority", func(t *testing.T) {
		r := newKfkRig(t, kfkOpts{})
		_, other := scCert(t, 77, nil, true)
		r.secret("other_ca", secrets.KindCertificate, map[string]string{"ca_pem": other})
		sink := &kfkSink{events: map[string]ingest.ChangeEvent{}}
		src := r.source(strings.Replace(kfkSecure, "bus_ca", "other_ca", 1))
		m := r.start(sink, func() []ingest.Source { return []ingest.Source{src} })
		kfkEventually(t, "tls_failed", func() bool { return kfkIs(m, ingest.KafkaFailed, ingest.KafkaReasonTLS) })
		if sink.pushCount() != 0 {
			t.Error("a message was taken from a broker that is not verified")
		}
	})
	t.Run("no CA of the source: the system's authorities do not know the test's", func(t *testing.T) {
		r := newKfkRig(t, kfkOpts{})
		sink := &kfkSink{events: map[string]ingest.ChangeEvent{}}
		src := r.source(`,"sasl":{"mechanism":"scram-sha-256","credential":{"secret_id":"bus_cred"}}`)
		m := r.start(sink, func() []ingest.Source { return []ingest.Source{src} })
		kfkEventually(t, "tls_failed", func() bool { return kfkIs(m, ingest.KafkaFailed, ingest.KafkaReasonTLS) })
	})
	t.Run("a broker with no TLS", func(t *testing.T) {
		r := newKfkRig(t, kfkOpts{plain: true})
		sink := &kfkSink{events: map[string]ingest.ChangeEvent{}}
		src := r.source(kfkSecure)
		m := r.start(sink, func() []ingest.Source { return []ingest.Source{src} })
		kfkEventually(t, "tls_failed", func() bool { return kfkIs(m, ingest.KafkaFailed, ingest.KafkaReasonTLS) })
		if strings.Contains(r.logText(), kfkPass) || strings.Contains(r.logText(), r.addr) {
			t.Errorf("a secret or an address is in the logs: %s", r.logText())
		}
	})
}

// [REQ-1338]
// A secret that is not allowed for the address of a broker is not opened: the consumer says secret_unusable and does not connect.
func TestKafkaASecretNotAllowedForTheBrokerIsNotUsed(t *testing.T) {
	r := newKfkRig(t, kfkOpts{})
	_, err := r.svc.Create(scCtx, secrets.CreateInput{ID: "elsewhere", Kind: secrets.KindPassword, Fields: secrets.NewFields(map[string]string{"username": kfkUser, "password": kfkPass}),
		Scope: []string{kfkSrc}, AllowedHosts: []secrets.Address{{Host: "other.example.test", Port: 9093}}})
	if err != nil {
		t.Fatal(err)
	}
	sink := &kfkSink{events: map[string]ingest.ChangeEvent{}}
	src := r.source(strings.Replace(kfkSecure, "bus_cred", "elsewhere", 1))
	m := r.start(sink, func() []ingest.Source { return []ingest.Source{src} })
	kfkEventually(t, "secret_unusable", func() bool { return kfkIs(m, ingest.KafkaFailed, ingest.KafkaReasonSecret) })
	if sink.pushCount() != 0 {
		t.Error("a consumer with no secret it may use read messages")
	}
}

// [REQ-1339]
// A source that is taken from the definitions the server reads (disabled, held or deleted) has its consumer ended, which leaves the group; when it is back the
// consumer goes on from the committed position.
func TestKafkaASourceThatIsNotAskedForHasNoConsumerAndGoesOnWhenItIsBack(t *testing.T) {
	r := newKfkRig(t, kfkOpts{})
	r.produce(0, kfkJSON(0), kfkJSON(1))
	src := r.source(kfkSecure)
	var mu sync.Mutex
	on := true
	sink := &kfkSink{events: map[string]ingest.ChangeEvent{}}
	var looks atomic.Int64
	m := r.start(sink, func() []ingest.Source {
		looks.Add(1)
		mu.Lock()
		defer mu.Unlock()
		if on {
			return []ingest.Source{src}
		}
		return nil
	})
	kfkEventually(t, "the first two", func() bool { return len(sink.ids()) == 2 && r.committed(0) == 2 })
	mu.Lock()
	on = false
	mu.Unlock()
	kfkEventually(t, "no consumer", func() bool { _, ok := kfkState(m); return !ok && len(m.Sources()) == 0 })
	r.produce(0, kfkJSON(2))
	seen := looks.Load()
	kfkEventually(t, "two more looks at the sources", func() bool { return looks.Load() >= seen+2 })
	if _, ok := kfkState(m); ok || len(sink.ids()) != 2 {
		t.Errorf("a source that is not asked for was read: %v", sink.ids())
	}
	mu.Lock()
	on = true
	mu.Unlock()
	kfkEventually(t, "the third message", func() bool { return len(sink.ids()) == 3 && r.committed(0) == 3 })
}

// [REQ-1337]
// Only one place of the unit that reads brokers opens the value of a secret (material.go, once), and no file of it turns an error into its words: a log or an
// error of this unit holds codes only.
func TestKafkaTheValueOfASecretIsRevealedInOnePlace(t *testing.T) {
	files, err := filepath.Glob("../kafkasource/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("the files of the unit: %v %v", files, err)
	}
	reveals := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				switch {
				case sel.Sel.Name == "Reveal":
					reveals[filepath.Base(f)]++
				case sel.Sel.Name == "Error" && len(call.Args) == 0:
					t.Errorf("%s turns an error into its words; a log of this unit holds codes only", f)
				}
			}
			return true
		})
	}
	if len(reveals) != 1 || reveals["material.go"] != 1 {
		t.Errorf("the places that reveal a secret: %v, want material.go once", reveals)
	}
}
