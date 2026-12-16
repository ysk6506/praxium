package httpsource

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The errors of this package are ingest.SourceError values and nothing else (and the error of the context, which is the
// caller's own). Their words are fixed: they hold no address, no query, no header, no body and no sentence of the
// standard library or of adapter.egress other than the fixed reason it gives. What is below them (the egress error) is
// kept for errors.As and never written out. The words go through MaskText once more, with the values of the secrets
// that are open, as a second wall.

var (
	errUnauthorized = errors.New("the source answered 401")
	errTooLarge     = errors.New("the response is larger than the limit")
)

func (rn *run) fail(kind, message string, cause error) *ingest.SourceError {
	return ingest.NewSourceError(kind, rn.clean(message), cause)
}

// transportError says what an error of a request or of reading its answer is. The error of the caller's context is given
// as it is, so that a cancellation is never taken for a failure of the source.
func (rn *run) transportError(ctx context.Context, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	var ee *egress.Error
	if !errors.As(err, &ee) {
		return rn.fail(ingest.SrcConnectionLost, "the connection to the source failed or broke", err)
	}
	switch ee.Kind {
	case egress.KindPolicy:
		return rn.fail(ingest.SrcPolicyDenied, "the policy of the server does not allow this connection: "+ee.Reason, err)
	case egress.KindResolve:
		if ee.Temporary() {
			return rn.fail(ingest.SrcConnectionLost, "the name of the source could not be resolved for now", err)
		}
		return rn.fail(ingest.SrcNameNotFound, "the name of the source has no address", err)
	case egress.KindConnect:
		return rn.fail(ingest.SrcConnectionLost, "the connection to the source failed or broke", err)
	case egress.KindTLS:
		return rn.fail(ingest.SrcTLSRejected, "the certificate of the source was refused: "+ee.Reason, err)
	case egress.KindTimeout:
		return rn.fail(ingest.SrcTimeout, "the source did not answer in time", err)
	case egress.KindRedirect:
		return rn.fail(ingest.SrcRequestRejected, redirectMessage(ee), err)
	case egress.KindCanceled:
		return context.Canceled
	}
	return rn.fail(ingest.SrcInternal, "the connection to the source failed in a way that is not known", err)
}

// pageValueError says what a failure of reading where the next page is. A value that is too long is a failure of the shape
// of the answer; any other is an address that may not be followed.
func (rn *run) pageValueError(ctx context.Context, err error) error {
	if errors.Is(err, errPageValue) {
		return rn.fail(ingest.SrcResponseFormat, "a value the source gave for the next page (a cursor or an address) is longer than "+strconv.Itoa(pageValueMax)+" bytes", nil)
	}
	return rn.transportError(ctx, err)
}

// statusError says what a status that is not a success is. The body of such an answer is never read.
func (rn *run) statusError(status int, token bool) *ingest.SourceError {
	code := strconv.Itoa(status)
	switch {
	case status == 401:
		return rn.fail(ingest.SrcAuthFailed, "the source refused the credentials (401)", errUnauthorized)
	case status == 403:
		return rn.fail(ingest.SrcAuthFailed, "the account may not read this (403)", nil)
	case status == 408:
		return rn.fail(ingest.SrcTimeout, "the source answered that the request took too long (408)", nil)
	case status == 429:
		return rn.fail(ingest.SrcRateLimited, "the source limits the requests (429)", nil)
	case status >= 500:
		return rn.fail(ingest.SrcSourceBusy, "the source failed or is busy ("+code+")", nil)
	}
	var cause error
	if status == 404 && !token { // the 404 of the request for a token is no value that is gone: no token was given
		cause = errNotFound
	}
	return rn.fail(ingest.SrcRequestRejected, "the source answered "+code+" to the request; the request, its path or its parameters may be wrong", cause)
}

// rpcErrorPaths are the places of the error object of a JSON-RPC response (the specification of JSON-RPC 2.0): a response that has no
// result has an error with a number code and a text message. They are kept with the places the pagination reads, so that an answer
// that came with a status of success and has an error in it is told as one.
var rpcErrorPaths = []ingest.Path{{"error", "code"}, {"error", "message"}}

// rpcAuthWords are the words of the message of a JSON-RPC error (in lower case) that say the credentials were refused or the account
// may not read: the specification gives no code for it, so a server says it in its message or with the code of the status of HTTP.
var rpcAuthWords = []string{"unauthorized", "unauthorised", "unauthenticated", "not authenticated", "authentication", "not authorized", "forbidden",
	"permission denied", "access denied", "invalid token", "token expired", "expired token", "invalid credential", "invalid api key", "invalid apikey"}

// rpcError says what the error object of a JSON-RPC response is, when the answer has one (in the places of rpcErrorPaths): the
// credentials were refused or the account may not read (code 401 or 403, or one of the words of rpcAuthWords in the message), or any
// other failure of the request. It gives nil for an answer with no error object. Only the number of the code is put in the words,
// never the message of the source.
func (rn *run) rpcError(doc map[string]any) error {
	var code, message string
	if text, ok := rpcErrorPaths[0].Pick(doc); ok {
		code = text
	}
	if text, ok := rpcErrorPaths[1].Pick(doc); ok {
		message = strings.ToLower(text)
	}
	if code == "" && message == "" {
		return nil
	}
	shown := ""
	if n, err := strconv.Atoi(code); err == nil {
		shown = " (code " + strconv.Itoa(n) + ")"
	}
	auth := code == "401" || code == "403"
	for _, w := range rpcAuthWords {
		auth = auth || strings.Contains(message, w)
	}
	if auth {
		return rn.fail(ingest.SrcAuthFailed, "the source answered with a JSON-RPC error that says the credentials were refused or the account may not read this"+shown, nil)
	}
	return rn.fail(ingest.SrcRequestRejected, "the source answered with a JSON-RPC error"+shown+"; the request, its path or its parameters may be wrong", nil)
}

// secretNotPutIn is the answer to a source that refers to a secret the store does not hold (REQ-440): a definition may be stored before
// its secret is put in, and the run and the check say what to do.
const secretNotPutIn = "the secret the source refers to is not put in yet: put its value in (praxium secret put) and try again; the source and its address stay as they are"

// openError says what a failure to open a secret is: the secret may not be used for this source and address, or is not
// there, or is of no use (the setting's); or the store or its key is at fault (the product's). The error of the caller's
// context is given as it is.
func openError(ctx context.Context, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	switch kernel.CodeOf(err) {
	case kernel.CodeNotFound:
		return ingest.NewSourceError(ingest.SrcSecretUnusable, secretNotPutIn, err)
	case secrets.CodeScopeDenied, secrets.CodeAddressDenied, secrets.CodeVersionRetired, kernel.CodeInvalidValue:
		return ingest.NewSourceError(ingest.SrcSecretUnusable, "the secret of the source cannot be used for this source and address, or does not exist", err)
	}
	return ingest.NewSourceError(ingest.SrcInternal, "the secret of the source could not be opened", err)
}

// transientError tells whether a retry of a GET may help: the source or the connection failed in a passing way.
func transientError(err error) bool {
	se, ok := ingest.SourceErrorOf(err)
	return ok && se.Class == ingest.CheckTransient
}

// ofTokenRequest says in the words of an error that it is the token request's when that request goes to another host than the
// API's: the host that failed is not the one the read is about, and a person reading "the certificate was refused" has to know
// which of the two it was. The kind, the class and what is under the error stay as they were.
func (rn *run) ofTokenRequest(p plan, err error) error {
	se, ok := ingest.SourceErrorOf(err)
	if !ok || !p.token || !rn.crossToken {
		return err
	}
	out := ingest.NewSourceError(se.Kind, rn.clean("the token request to the authentication host: "+se.Message), se.Err)
	if se.Detail != "" {
		out = out.WithDetail(se.Detail)
	}
	return out
}

// redirectMessage tells a redirect that is not followed: the status, and where it points to when the source said (ADR-0091, ADR-0239).
// The place has no query, and the secrets of the source are taken out of the message by fail.
func redirectMessage(ee *egress.Error) string {
	text := "the source answered with a redirect"
	if ee.Status != 0 {
		text += " (" + strconv.Itoa(ee.Status) + ")"
	}
	text += ", which is not followed; the address of the source or of the request may have moved"
	if ee.Location != "" {
		text += ". It points to " + ee.Location
	}
	return text
}
