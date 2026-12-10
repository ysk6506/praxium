package alert

import (
	"context"
	"log/slog"
	"time"
)

// Message is what the sender hands over to a route: the body, and the key the receiver may tell the same message by (the Idempotency-Key).
type Message struct {
	Route string
	Key   string
	Event string
	Body  []byte
	// Attempt is which try this is, from 1.
	Attempt int
}

// The codes of a failure to hand over. They are all a delivery keeps of what went wrong: no address, no answer and no secret.
const (
	// CodeNoRoute is a route that has no place to hand over to.
	CodeNoRoute = "no_route"
	// CodeSecret is a secret that cannot be opened for the route.
	CodeSecret = "secret"
	// CodeConnect is a connection that could not be made, or that broke.
	CodeConnect = "connect"
	// CodeTimeout is an answer that did not come in time.
	CodeTimeout = "timeout"
	// CodeRefused is an answer of the receiver that says the message is wrong (a 4xx other than 408 and 429): trying again would be the same.
	CodeRefused = "refused"
	// CodeServer is an answer of the receiver that says it cannot take it now (a 5xx, 408 or 429).
	CodeServer = "server_error"
)

// SendError is why a message was not handed over, and whether trying again may help.
type SendError struct {
	Code      string
	Retryable bool
}

func (e *SendError) Error() string { return "the alert could not be handed over: " + e.Code }

// Sender hands a message over to the owner of a route. It is the port the webhook adapter implements (REQ-1241); it keeps the address and the secret of a
// route to itself.
type Sender interface {
	Send(ctx context.Context, m Message) *SendError
}

// The way a delivery is tried again (assumptions, to measure in the closed beta): the waits between the tries, and how many tries a message gets.
var retryWaits = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour}

// MaxAttempts is how many times a message is tried before it is given up as dead.
var MaxAttempts = len(retryWaits) + 1

// sendTimeout is how long one try may take.
const sendTimeout = 20 * time.Second

// dispatcher hands over what is due.
type dispatcher struct {
	st     Store
	sender Sender
	clock  interface{ Now() time.Time }
	log    *slog.Logger
}

// run hands over the deliveries that are due, oldest first, and says how many it tried.
func (d *dispatcher) run(ctx context.Context) (int, error) {
	now := d.clock.Now().UTC()
	due, err := d.st.DueDeliveries(ctx, now, 50)
	if err != nil {
		return 0, err
	}
	for _, del := range due {
		res := d.try(ctx, del, now)
		if err := d.st.FinishDelivery(ctx, del.ID, res); err != nil {
			return 0, err
		}
	}
	return len(due), nil
}

// try sends one delivery and says how it came out.
func (d *dispatcher) try(ctx context.Context, del Delivery, now time.Time) Result {
	if d.sender == nil {
		return failed(del, now, CodeNoRoute, false)
	}
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	serr := d.sender.Send(sctx, Message{Route: del.Route, Key: del.Key, Event: del.Event, Body: del.Body, Attempt: del.Attempts + 1})
	if serr == nil {
		return Result{State: DeliverySent, Attempts: del.Attempts + 1, At: now}
	}
	if d.log != nil {
		d.log.Warn("an alert could not be handed over", slog.String("route", del.Route), slog.String("code", serr.Code), slog.Int("attempt", del.Attempts+1), slog.String("issue_id", del.IssueID))
	}
	return failed(del, now, serr.Code, serr.Retryable)
}

// failed is the result of a try that did not go through: tried again after a wait, or dead when it may not be tried again or the tries are used up.
func failed(del Delivery, now time.Time, code string, retry bool) Result {
	n := del.Attempts + 1
	if !retry || n >= MaxAttempts {
		return Result{State: DeliveryDead, Attempts: n, At: now, NextAt: now, Error: code}
	}
	return Result{State: DeliveryFailed, Attempts: n, At: now, NextAt: now.Add(retryWaits[n-1]), Error: code}
}
