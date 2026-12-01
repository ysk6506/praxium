package main

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// srkDialKind dials addr with the run's dialer, with a short deadline, and gives the kind of the egress failure ("" when
// it connected). plain marks the dial as one without TLS.
func srkDialKind(t *testing.T, run *sourceRun, addr string, plain bool) egress.Kind {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if plain {
		ctx = egress.WithPlaintext(ctx)
	}
	conn, err := run.dialer.DialContext(ctx, "tcp", addr)
	if err == nil {
		_ = conn.Close()
		return ""
	}
	var ee *egress.Error
	if !errors.As(err, &ee) {
		t.Fatalf("a dial failed with %T", err)
	}
	return ee.Kind
}

// srkOwn makes the endpoints of the server's own database from a connection string.
func srkOwn(t *testing.T, dsn string) []pgconn.Endpoint {
	t.Helper()
	out, err := pgconn.Endpoints(dsn)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// [REQ-711]
// The egress of a run keeps the sources away from the server: the address it listens on, and every server of its own
// PostgreSQL port by port (a socket or a loopback host is every address of this machine at that port, an IP address is
// itself, a name is looked up for each run). The other ports of the same addresses stay open. A name that cannot be looked
// up stops the run, as transient, rather than leave the database open.
func TestSrkTheEgressOfARunKeepsTheServerAndItsOwnDatabaseAway(t *testing.T) {
	api := srkNewAPI(t, srkTok1)
	r := srkNewRig(t)
	r.srkDefine(srkHTTPSource("src_a", "http://127.0.0.1:1/v1", ""), "src_a")
	r.kit.self = netip.MustParseAddrPort("127.0.0.1:" + strconv.Itoa(api.srkPort()))
	r.kit.ownDB = append(srkOwn(t, "host=/var/run/postgresql port=5544 dbname=praxium"), srkOwn(t, "host=192.0.2.20,db.example.test port=5432,6543 dbname=praxium")...)
	r.kit.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		r.looked = append(r.looked, host)
		return []netip.Addr{netip.MustParseAddr("192.0.2.30"), netip.MustParseAddr("::1")}, nil
	}
	run := r.srkBegin()
	for _, c := range []struct {
		addr string
		want egress.Kind
	}{
		{"127.0.0.1:" + strconv.Itoa(api.srkPort()), egress.KindPolicy}, // the server itself
		{"127.0.0.1:5544", egress.KindPolicy},                            // its database on a socket, reached over the loopback
		{"[::1]:5544", egress.KindPolicy},
		{"192.0.2.20:5432", egress.KindPolicy}, // its database at an IP address
		{"192.0.2.30:6543", egress.KindPolicy}, // its database by a name
		{"127.0.0.1:6543", egress.KindPolicy},  // the name answered the loopback too
	} {
		if got := srkDialKind(t, run, c.addr, false); got != c.want {
			t.Errorf("%s: %q, want %q", c.addr, got, c.want)
		}
	}
	// another port of the loopback is not the database: the dial is tried (and nobody listens there)
	if got := srkDialKind(t, run, "127.0.0.1:5545", false); got == egress.KindPolicy {
		t.Errorf("another port of the loopback is refused by the policy")
	}
	if !slices.Equal(r.looked, []string{"db.example.test"}) {
		t.Errorf("the names looked up: %v", r.looked)
	}
	// a name that is not answered: the run does not start
	r.kit.resolve = func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no such host") }
	_, err := r.kit.beginRun(context.Background(), nil)
	if setupClass(err) != ingest.EndTransient || kernel.CodeOf(err) != codeOwnDatabaseUnresolved || !strings.Contains(errText(err), "db.example.test") {
		t.Errorf("a name of the database that is not answered: %v", err)
	}
}

// [REQ-711]
// A connection without TLS goes to the loopback only unless the operator's plaintext ranges name the address; the
// operator's deny ranges are refused; the ranges that are always refused (the metadata of the clouds) stay refused even
// when every address may be reached without TLS. A postgres source that points at the server's own database is refused
// before it connects, and the error names no value of its secret.
func TestSrkTheOperatorsRangesOpenAndCloseOnlyWhatTheySay(t *testing.T) {
	r := srkNewRig(t)
	r.srkDefine(srkPGSource("src_db", "127.0.0.1", 5544, "sec_db"), "src_db")
	r.e.secOk("svc_reader\n"+secPass+"\n", "put", "sec_db", "-kind", "password", "-data-dir", r.e.dataDir, "-secrets-key-file", r.keyFile,
		"-scope", "src_db", "-host", "127.0.0.1:5544")
	r.kit.ownDB = srkOwn(t, "host=localhost port=5544 dbname=praxium")
	run := r.srkBegin()
	if got := srkDialKind(t, run, "192.0.2.10:80", true); got != egress.KindPolicy {
		t.Errorf("plain text to an address outside the loopback by default: %q", got)
	}
	if got := srkDialKind(t, run, "127.0.0.1:5545", true); got == egress.KindPolicy {
		t.Errorf("plain text on the loopback is refused")
	}
	_, err := srkRead(t, run, "src_db")
	var se *ingest.SourceError
	if !errors.As(err, &se) || se.Kind != ingest.SrcPolicyDenied {
		t.Errorf("a postgres source on the server's own database: %v", err)
	}
	srkNoValue(t, errText(err), secPass)
	var e1, e2 error
	r.kit.plain, r.kit.deny, e1 = (sourceOptions{plaintextRanges: "192.0.2.0/24"}).ranges()
	_, r.kit.deny, e2 = (sourceOptions{denyRanges: "10.9.0.0/16"}).ranges()
	if e1 != nil || e2 != nil {
		t.Fatal(e1, e2)
	}
	run = r.srkBegin()
	if got := srkDialKind(t, run, "192.0.2.10:80", true); got == egress.KindPolicy {
		t.Errorf("plain text to a range of the operator is refused")
	}
	if got := srkDialKind(t, run, "10.9.1.1:443", false); got != egress.KindPolicy {
		t.Errorf("an address of the deny ranges: %q", got)
	}
	r.kit.plain, _, _ = (sourceOptions{plaintextRanges: "0.0.0.0/0,::/0"}).ranges()
	run = r.srkBegin()
	for _, addr := range []string{"169.254.169.254:80", "[fd00:ec2::254]:80", "10.9.1.1:80"} {
		if got := srkDialKind(t, run, addr, true); got != egress.KindPolicy {
			t.Errorf("%s with every address open to plain text: %q", addr, got)
		}
	}
}
