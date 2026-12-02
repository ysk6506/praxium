package httpapi

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// [REQ-148]
// A request that waited in the listener's queue before Serve began (one sent right after the program announced that it was
// ready) is answered 200 by /v1/health/started on its first try: Serve marks the server started before it accepts anything.
func TestHssTheFirstRequestServeAcceptsFindsTheServerStarted(t *testing.T) {
	srv, _ := newInternal(t, 0)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + ln.Addr().String()
	// the request is sent before Serve runs: the connection waits in the queue of the listener
	answered := make(chan int, 1)
	go func() {
		resp, err := http.Get(base + "/v1/health/started")
		if err != nil {
			answered <- -1
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		answered <- resp.StatusCode
	}()
	time.Sleep(50 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	select {
	case code := <-answered:
		if code != http.StatusOK {
			t.Fatalf("the first /v1/health/started = %d, want 200", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first request was never answered")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after the context ended")
	}
}
