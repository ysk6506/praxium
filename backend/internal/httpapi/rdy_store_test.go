package httpapi_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

// The readiness of the server follows its storage (ADR-0252). Every helper starts with rdy.

// rdyStore is a store of KGs that says whether it answers, and counts how often it was asked.
type rdyStore struct {
	httpapi.KGSource
	err   error
	asked *int
}

func (s rdyStore) Ready(context.Context) error {
	*s.asked++
	return s.err
}

// [REQ-1842] A server whose storage does not answer is not ready: the route answers 503 with the reason, and the storage is asked once for a burst of calls.
func TestRdyTheServerIsNotReadyWhileItsStorageDoesNotAnswer(t *testing.T) {
	asked := 0
	w := buildKGWorld(t, kgOptions{wrap: func(s *graph.ScratchStore) httpapi.KGSource {
		return rdyStore{KGSource: s, err: errors.New("connection refused"), asked: &asked}
	}}, access.RoleViewer)
	for i := 0; i < 5; i++ {
		r := w.get("/v1/health/ready")
		prob := r.json(t)
		params, _ := prob["params"].(map[string]any)
		if r.status != 503 || prob["code"] != "server.unavailable" || params["reason"] != "store_unreachable" {
			t.Fatalf("a storage that does not answer: %d %v", r.status, prob)
		}
	}
	if asked != 1 {
		t.Fatalf("the storage is asked once for a burst of calls: %d", asked)
	}
}

// [REQ-1842] A server whose storage answers is ready.
func TestRdyTheServerIsReadyWhileItsStorageAnswers(t *testing.T) {
	asked := 0
	w := buildKGWorld(t, kgOptions{wrap: func(s *graph.ScratchStore) httpapi.KGSource { return rdyStore{KGSource: s, asked: &asked} }}, access.RoleViewer)
	if r := w.get("/v1/health/ready"); r.status != 200 || asked != 1 {
		t.Fatalf("a storage that answers: %d %v, asked %d", r.status, r.json(t), asked)
	}
}

// rdySilent is a store whose probe connects to an address that accepts the connection and never answers, and waits for the answer in a read that does not look at the context,
// as the database driver does while it waits for the server (the cancel of its context does not end a read that is out).
type rdySilent struct {
	httpapi.KGSource
	addr string
}

func (s rdySilent) Ready(context.Context) error {
	conn, err := net.Dial("tcp", s.addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Read(make([]byte, 1))
	return err
}

// [REQ-1851] A storage that accepts the connection and never answers (a database that is stopped) keeps the route to the 2 seconds it says, not the 5 seconds of the driver, and a
// call that comes while the probe is still out is answered at once and does not send a second probe.
func TestRdyAStorageThatSaysNothingIsAnsweredIn2Seconds(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu    sync.Mutex
		held  []net.Conn
		count int
	)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) { // the listener is closed when the test ends
					t.Errorf("the silent address stopped accepting: %v", err)
				}
				return
			}
			mu.Lock()
			held, count = append(held, c), count+1
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			_ = c.Close()
		}
	})
	w := buildKGWorld(t, kgOptions{wrap: func(s *graph.ScratchStore) httpapi.KGSource { return rdySilent{KGSource: s, addr: ln.Addr().String()} }}, access.RoleViewer)
	// The route is asked in a goroutine and waited for with a limit: a route that waits for the silent address would not answer before the test is over.
	ask := func(limit time.Duration) (reply, bool) {
		answer := make(chan reply, 1)
		go func() { answer <- w.get("/v1/health/ready") }()
		select {
		case r := <-answer:
			return r, true
		case <-time.After(limit):
			return reply{}, false
		}
	}
	r, ok := ask(3500 * time.Millisecond) // 2 seconds and the time the machine takes
	if !ok {
		t.Fatal("the route did not answer within 3.5 seconds of a silent storage")
	}
	params, _ := r.json(t)["params"].(map[string]any)
	if r.status != 503 || params["reason"] != "store_unreachable" {
		t.Fatalf("a silent storage: %d %v", r.status, r.json(t))
	}
	if r, ok = ask(500 * time.Millisecond); !ok || r.status != 503 {
		t.Fatalf("a call while the probe is out is answered at once: %v %d", ok, r.status)
	}
	mu.Lock()
	defer mu.Unlock()
	if count != 1 {
		t.Fatalf("the silent address was asked to connect %d times, want once", count)
	}
}
