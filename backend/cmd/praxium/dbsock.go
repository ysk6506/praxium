package main

import (
	"context"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The sockets of the server's own PostgreSQL connections (REQ-556, ADR-0247). A peer that vanished without closing (a firewall that drops the flow, a node
// that lost its network) is noticed by the operating system only after hours unless the socket says otherwise. Two settings make it seconds: TCP keepalive
// probes an idle connection (idle time, interval, count) and TCP_USER_TIMEOUT closes a connection whose sent data nobody acknowledges. With the defaults
// below a dead idle connection is found in 10 + 3 x 5 = 25 seconds and a dead busy one in 30 seconds. A statement that merely runs long is not touched:
// the server acknowledges the data it was sent, and the limits of the roles (statement_timeout and the like, pgconn.DefaultLimits) judge how long it may take.

// The defaults of the settings of a socket.
const (
	defaultTCPKeepIdle     = 10 * time.Second
	defaultTCPKeepInterval = 5 * time.Second
	defaultTCPKeepCount    = 3
	defaultTCPUserTimeout  = 30 * time.Second
)

// tcpSettings are the settings of the sockets to PostgreSQL. A zero value takes the default; a negative value turns that setting off (a negative idle time
// turns keepalive off, a negative user timeout turns TCP_USER_TIMEOUT off).
type tcpSettings struct {
	keepIdle, keepInterval time.Duration
	keepCount              int
	userTimeout            time.Duration
}

// resolved fills the defaults; a setting that is off stays negative.
func (s tcpSettings) resolved() tcpSettings {
	if s.keepIdle == 0 {
		s.keepIdle = defaultTCPKeepIdle
	}
	if s.keepInterval == 0 {
		s.keepInterval = defaultTCPKeepInterval
	}
	if s.keepCount == 0 {
		s.keepCount = defaultTCPKeepCount
	}
	if s.userTimeout == 0 {
		s.userTimeout = defaultTCPUserTimeout
	}
	return s
}

// dialer is the dialer of the pools with these settings.
func (s tcpSettings) dialer() pgconn.Dialer {
	s = s.resolved()
	d := net.Dialer{}
	if s.keepIdle > 0 {
		d.KeepAliveConfig = net.KeepAliveConfig{Enable: true, Idle: s.keepIdle, Interval: max(s.keepInterval, time.Second), Count: max(s.keepCount, 1)}
	} else {
		d.KeepAlive = -1
	}
	if s.userTimeout > 0 {
		d.Control = func(network, _ string, c syscall.RawConn) error {
			if !strings.HasPrefix(network, "tcp") {
				return nil // a connection through a socket file has no TCP
			}
			return setUserTimeout(c, s.userTimeout)
		}
	}
	return socketDialer{d: d}
}

// socketDialer is the dialer of the driver (pq.Dialer and pq.DialerContext) over a net.Dialer.
type socketDialer struct{ d net.Dialer }

func (s socketDialer) Dial(network, address string) (net.Conn, error) {
	return s.d.Dial(network, address)
}

func (s socketDialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return s.d.DialContext(ctx, network, address)
}

func (s socketDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return s.d.DialContext(ctx, network, address)
}
