package httpapi_test

import (
	"context"
	"errors"
	"testing"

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
