package main

import (
	"errors"
	"fmt"
	"net"
	"syscall"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// listenError says why the address cannot be used; the common case, a port in use, names the way out.
func listenError(addr string, err error) error {
	if errors.Is(err, syscall.EADDRINUSE) {
		return kernel.Wrap(kernel.CodeInvalidValue, err, fmt.Sprintf("cannot listen on %s: the address is already in use; stop the program that uses it or choose another with -addr", addr))
	}
	return kernel.Wrap(kernel.CodeInvalidValue, err, "cannot listen")
}

func listenOn(d wiring, addr string) (net.Listener, error) {
	ln, err := d.listen(addr)
	if err != nil {
		return nil, listenError(addr, err)
	}
	return ln, nil
}

// addrLease holds the listener from the moment the address is taken until the server serves on it, and gives the
// address back when the start fails on the way.
type addrLease struct {
	ln      net.Listener
	serving bool
}

// take opens the address unless it is already open.
func (l *addrLease) take(d wiring, addr string) error {
	if l.ln != nil {
		return nil
	}
	ln, err := listenOn(d, addr)
	if err != nil {
		return err
	}
	l.ln = ln
	return nil
}

// takeEarly opens the address now when the plan wants a taken port to fail before the load, and does nothing otherwise.
func (l *addrLease) takeEarly(early bool, d wiring, addr string) error {
	if !early {
		return nil
	}
	return l.take(d, addr)
}

func (l *addrLease) release() {
	if l.ln != nil && !l.serving {
		_ = l.ln.Close()
	}
}
