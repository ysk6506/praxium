//go:build !linux

package main

import (
	"net"
	"syscall"
	"time"
)

// userTimeoutSupported says that this system can set TCP_USER_TIMEOUT: only Linux can; elsewhere keepalive alone finds a dead peer.
const userTimeoutSupported = false

func setUserTimeout(syscall.RawConn, time.Duration) error { return nil }

func userTimeoutOf(net.Conn) (time.Duration, bool) { return 0, false }

func keepaliveOf(net.Conn) (on bool, idle, interval time.Duration, count int, ok bool) {
	return false, 0, 0, 0, false
}
