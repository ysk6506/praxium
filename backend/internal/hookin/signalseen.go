package hookin

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// A signal that was sent again with the Webhook-Id of a message the entrance took is answered as the data webhooks answer a message they had: accepted, with duplicate true, and
// no new mark. The ids are kept by this server for a day, not across a restart (a signal that is taken twice is one signal that waits all the same, so a restart costs nothing).
const (
	messageMemory   = 24 * time.Hour
	maxMessagesKept = 8192
)

// messageLedger is the ids of the messages of signals taken lately, by (source, webhook, id).
type messageLedger struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

// seenBefore says whether the message was taken within the memory of the ledger.
func (l *messageLedger) seenBefore(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	at, ok := l.seen[key]
	return ok && now.Sub(at) < messageMemory
}

// remember keeps the message, and drops the ones that are over (and the oldest when the ledger is full).
func (l *messageLedger) remember(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string]time.Time{}
	}
	if len(l.seen) >= maxMessagesKept {
		oldest, oldestAt := "", now
		for k, at := range l.seen {
			if now.Sub(at) >= messageMemory {
				delete(l.seen, k)
			} else if at.Before(oldestAt) || oldest == "" {
				oldest, oldestAt = k, at
			}
		}
		if len(l.seen) >= maxMessagesKept {
			delete(l.seen, oldest)
		}
	}
	l.seen[key] = now
}

// answerSignal answers that the signal was taken (202), and whether it is one that was taken before.
func (q *request) answerSignal(duplicate bool) {
	if duplicate {
		q.h.counts.add("duplicate")
	} else {
		q.h.counts.add("accepted")
	}
	q.w.Header().Set("Content-Type", "application/json")
	q.w.WriteHeader(http.StatusAccepted)
	_, _ = io.WriteString(q.w, `{"data":{"accepted":true,"duplicate":`+strconv.FormatBool(duplicate)+`},"meta":{}}`)
}

// messageID is the id of the message the sender gave (the header Webhook-Id), empty when it gave none or one that is too long to be an id.
func (q *request) messageID() string {
	id := strings.TrimSpace(q.r.Header.Get(HeaderMessageID))
	if len(id) > maxHeaderValue {
		return ""
	}
	return id
}

// takeMessage is steps 8 and 9 of a call that is proven and for a source that receives: a signal that came before is answered as such, the rate of the webhook is taken, and the
// message is received (records) or marked (signal).
func (q *request) takeMessage() {
	h, ctx := q.h, q.r.Context()
	message := q.messageID()
	if q.hook.Kind == ingest.WebhookSignal && message != "" && h.taken.seenBefore(q.key+"|"+message, q.start) {
		q.answerSignal(true)
		return
	}
	if wait, ok := h.takeRate(q.key, q.hook.Limits); !ok {
		h.counts.add("rate_limited")
		h.problem(q.w, "rate_limited.webhook_rate", nil, wait)
		return
	}
	if q.hook.Kind == ingest.WebhookRecords {
		q.receiveRecords()
		return
	}
	if err := h.cfg.Sink.Signal(ctx, q.source, q.webhook, q.messageID()); err != nil {
		h.cfg.Logger.Error("a signal could not be marked", "webhook", q.key, "error", kernel.CodeOf(err))
		q.w.Header().Set("Retry-After", "5")
		h.problem(q.w, "server.unavailable", nil, 0)
		return
	}
	if message != "" {
		h.taken.remember(q.key+"|"+message, q.start)
	}
	q.answerSignal(false)
}
