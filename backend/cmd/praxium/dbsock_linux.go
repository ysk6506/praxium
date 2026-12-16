//go:build linux

package main

import (
	"net"
	"syscall"
	"time"
)

// tcpUserTimeout is TCP_USER_TIMEOUT of Linux (the syscall package does not name it).
const tcpUserTimeout = 0x12

// userTimeoutSupported says that this system can set TCP_USER_TIMEOUT.
const userTimeoutSupported = true

// setUserTimeout sets how long sent data may stay unacknowledged before the system closes the connection.
func setUserTimeout(c syscall.RawConn, d time.Duration) error {
	var serr error
	if err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout, int(d.Milliseconds()))
	}); err != nil {
		return err
	}
	return serr
}

// userTimeoutOf reads TCP_USER_TIMEOUT of a TCP connection back (for the tests).
func userTimeoutOf(conn net.Conn) (time.Duration, bool) {
	tc, ok := conn.(*net.TCPConn)
	if !ok {
		return 0, false
	}
	raw, err := tc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var ms int
	var serr error
	if err := raw.Control(func(fd uintptr) { ms, serr = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout) }); err != nil || serr != nil {
		return 0, false
	}
	return time.Duration(ms) * time.Millisecond, true
}

// keepaliveOf reads the keepalive settings of a TCP connection back (for the tests): whether it is on, the idle time, the interval and the count.
func keepaliveOf(conn net.Conn) (on bool, idle, interval time.Duration, count int, ok bool) {
	tc, isTCP := conn.(*net.TCPConn)
	if !isTCP {
		return false, 0, 0, 0, false
	}
	raw, err := tc.SyscallConn()
	if err != nil {
		return false, 0, 0, 0, false
	}
	var serr [4]error
	var v [4]int
	if err := raw.Control(func(fd uintptr) {
		v[0], serr[0] = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_KEEPALIVE)
		v[1], serr[1] = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_TCP, syscall.TCP_KEEPIDLE)
		v[2], serr[2] = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_TCP, syscall.TCP_KEEPINTVL)
		v[3], serr[3] = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_TCP, syscall.TCP_KEEPCNT)
	}); err != nil {
		return false, 0, 0, 0, false
	}
	for _, e := range serr {
		if e != nil {
			return false, 0, 0, 0, false
		}
	}
	return v[0] != 0, time.Duration(v[1]) * time.Second, time.Duration(v[2]) * time.Second, v[3], true
}
