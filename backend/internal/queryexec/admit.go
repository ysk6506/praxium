package queryexec

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// admit takes a place in the pool without waiting, and a share of the account. Both are given back by the function it returns. A pool that is
// full does not make a caller wait behind it: the answer is "busy" (REQ-584).
func (e *Executor) admit(kind pgconn.PoolKind, r Request) (func(), *Error) {
	busy := func(why string) *Error {
		x := newError(ReasonBusy, nil)
		x.Message += " (" + why + ")"
		x.RetryAfter = time.Second
		return x
	}
	key := string(kind) + "/" + r.Caller.Account
	e.mu.Lock()
	if e.perAcct[key] >= e.cfg.PerAccount {
		e.mu.Unlock()
		return nil, busy("the account has its share of queries running")
	}
	e.perAcct[key]++
	e.mu.Unlock()
	undo := func() {
		e.mu.Lock()
		if e.perAcct[key]--; e.perAcct[key] <= 0 {
			delete(e.perAcct, key)
		}
		e.mu.Unlock()
	}
	select {
	case e.slots[kind] <- struct{}{}:
	default:
		undo()
		return nil, busy("the pool is full")
	}
	if r.ReadAt > 0 {
		select {
		case e.pins <- struct{}{}:
			return func() { <-e.pins; <-e.slots[kind]; undo() }, nil
		default:
			<-e.slots[kind]
			undo()
			return nil, busy("reads of an older change number are running as many as they may")
		}
	}
	return func() { <-e.slots[kind]; undo() }, nil
}

// installToken is the token of the installation that the names of the roles carry.
func (e *Executor) installToken(ctx context.Context) (string, error) {
	e.tokenMu.Lock()
	defer e.tokenMu.Unlock()
	if e.token != "" {
		return e.token, nil
	}
	var token string
	if err := e.pool.Handle(pgconn.ReadPool).QueryRowContext(ctx, `SELECT token FROM install_token WHERE id = 1`).Scan(&token); err != nil {
		return "", newError(ReasonInternal, err)
	}
	if err := pgschema.CheckInstallToken(token); err != nil {
		return "", newError(ReasonInternal, err)
	}
	e.token = token
	return token, nil
}
