package egress

import (
	"net"
	"testing"
)

// [REQ-1801]
// A connection that the other side refuses (nothing listens at the port) is told apart from one that broke, so that the cause of a run can say which.
func TestWroARefusedConnectionIsToldApartFromOneThatBroke(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	_, dialErr := net.Dial("tcp", addr)
	if dialErr == nil {
		t.Skip("something listens at the port that was just closed")
	}
	got, ok := Sanitize(dialErr).(*Error)
	if !ok || got.Kind != KindConnect || !got.Refused {
		t.Fatalf("a refused connection: %+v", got)
	}
	if text := got.Error(); text != "egress connect: the connection failed or broke" {
		t.Errorf("the words of the error changed: %q", text)
	}
	if broke, ok := Sanitize(net.ErrClosed).(*Error); !ok || broke.Refused {
		t.Errorf("a connection that broke is no refused one: %+v", broke)
	}
}
