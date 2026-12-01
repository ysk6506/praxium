package pgconn_test

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// [REQ-711]
// Endpoints reads every server a connection string names, as the driver reaches it: a socket, localhost, the default host
// and a loopback address are this machine; an IP address (or hostaddr, which wins over the host) is itself; a name stays a
// name; a missing port is 5432. A string that cannot be read is refused without its text.
func TestEndpointsReadEveryServerOfAConnectionString(t *testing.T) {
	for _, c := range []struct {
		dsn  string
		want []pgconn.Endpoint
	}{
		{"host=/var/run/postgresql port=5544 dbname=x", []pgconn.Endpoint{{Host: "/var/run/postgresql", Port: 5544, Local: true}}},
		{"dbname=x", []pgconn.Endpoint{{Host: "localhost", Port: 5432, Local: true}}},
		{"postgres://u@127.0.0.1:6000/x", []pgconn.Endpoint{{Host: "127.0.0.1", Addr: netip.MustParseAddr("127.0.0.1"), Port: 6000, Local: true}}},
		{"host=db.example.test hostaddr=192.0.2.5 dbname=x", []pgconn.Endpoint{{Host: "db.example.test", Addr: netip.MustParseAddr("192.0.2.5"), Port: 5432}}},
		{"host=192.0.2.20,db.example.test,::1 port=5432,6543,7000 dbname=x", []pgconn.Endpoint{
			{Host: "192.0.2.20", Addr: netip.MustParseAddr("192.0.2.20"), Port: 5432},
			{Host: "db.example.test", Port: 6543},
			{Host: "::1", Addr: netip.MustParseAddr("::1"), Port: 7000, Local: true}}},
	} {
		got, err := pgconn.Endpoints(c.dsn)
		if err != nil || len(got) != len(c.want) {
			t.Errorf("%s: %+v %v", c.dsn, got, err)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: endpoint %d is %+v, want %+v", c.dsn, i, got[i], c.want[i])
			}
		}
	}
	const secret = "zq-fake-pw-5150"
	if _, err := pgconn.Endpoints("host=db.example.test password=" + secret + " port=notaport"); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("a string that cannot be read: %v", err)
	}
}
