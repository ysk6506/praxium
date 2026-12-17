package main

import (
	"context"
	"net"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// listenLoopback accepts the connections of a test and keeps them open until it ends.
func listenLoopback(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var kept []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			kept = append(kept, c)
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		<-done
		for _, c := range kept {
			_ = c.Close()
		}
	})
	return l.Addr().String()
}

func dialWith(t *testing.T, s tcpSettings, addr string) net.Conn {
	t.Helper()
	d, ok := s.dialer().(interface {
		DialContext(ctx context.Context, network, address string) (net.Conn, error)
	})
	if !ok {
		t.Fatal("the dialer is not a DialerContext")
	}
	c, err := d.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// [REQ-556] [REQ-1683]
func TestDbsTheDefaultsOfTheSocketAreTheDocumentedOnes(t *testing.T) {
	got := tcpSettings{}.resolved()
	if got.keepIdle != 10*time.Second || got.keepInterval != 5*time.Second || got.keepCount != 3 || got.userTimeout != 30*time.Second {
		t.Fatalf("the defaults: %+v", got)
	}
	set := tcpSettings{keepIdle: time.Minute, keepInterval: 2 * time.Second, keepCount: 9, userTimeout: 5 * time.Second}.resolved()
	if set.keepIdle != time.Minute || set.keepInterval != 2*time.Second || set.keepCount != 9 || set.userTimeout != 5*time.Second {
		t.Fatalf("a value that is given is kept: %+v", set)
	}
	if off := (tcpSettings{keepIdle: -1, userTimeout: -1}).resolved(); off.keepIdle >= 0 || off.userTimeout >= 0 {
		t.Fatalf("a negative value stays off: %+v", off)
	}
}

// [REQ-556] [REQ-1683]
// The socket of a connection has the settings: keepalive on with the idle time, interval and count that were asked, and TCP_USER_TIMEOUT where the system has it.
func TestDbsASocketHasKeepaliveAndTheUserTimeout(t *testing.T) {
	if runtime.GOOS != "linux" { // the settings are read back on Linux only; elsewhere the socket is still made with them
		dialWith(t, tcpSettings{}, listenLoopback(t))
		return
	}
	addr := listenLoopback(t)
	c := dialWith(t, tcpSettings{keepIdle: 7 * time.Second, keepInterval: 3 * time.Second, keepCount: 4, userTimeout: 12 * time.Second}, addr)
	on, idle, interval, count, ok := keepaliveOf(c)
	if !ok || !on || idle != 7*time.Second || interval != 3*time.Second || count != 4 {
		t.Errorf("keepalive: on=%v idle=%v interval=%v count=%v ok=%v", on, idle, interval, count, ok)
	}
	if got, ok := userTimeoutOf(c); !ok || got != 12*time.Second {
		t.Errorf("TCP_USER_TIMEOUT: %v %v", got, ok)
	}
	def := dialWith(t, tcpSettings{}, addr)
	if on, idle, _, count, _ := keepaliveOf(def); !on || idle != 10*time.Second || count != 3 {
		t.Errorf("the defaults on a socket: on=%v idle=%v count=%v", on, idle, count)
	}
	if got, _ := userTimeoutOf(def); got != 30*time.Second {
		t.Errorf("the default user timeout: %v", got)
	}
	none := dialWith(t, tcpSettings{keepIdle: -1, userTimeout: -1}, addr)
	if on, _, _, _, _ := keepaliveOf(none); on {
		t.Errorf("keepalive was turned off and is on")
	}
	if got, _ := userTimeoutOf(none); got != 0 {
		t.Errorf("TCP_USER_TIMEOUT was turned off and is %v", got)
	}
}

type countingDialer struct {
	pgconn.Dialer
	n *atomic.Int64
}

func (c countingDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	c.n.Add(1)
	return c.Dialer.(interface {
		DialContext(ctx context.Context, network, address string) (net.Conn, error)
	}).DialContext(ctx, network, address)
}

// [REQ-556] [REQ-1683]
// The pools of the product open every connection through the dialer they are given, the server lock included.
func TestDbsThePoolsOpenTheirConnectionsThroughTheDialer(t *testing.T) {
	pgconn.TestInParallel(t)
	var n atomic.Int64
	pool, err := pgconn.Open(context.Background(), pgconn.Config{DSN: pgconn.NewTestDatabase(t), Dialer: countingDialer{Dialer: tcpSettings{}.dialer(), n: &n}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if n.Load() == 0 {
		t.Fatal("no connection was opened through the dialer")
	}
}
