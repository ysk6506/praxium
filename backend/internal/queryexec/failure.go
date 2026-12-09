package queryexec

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// failed turns an error of the driver or of a context into the error of the executor.
func (e *Executor) failed(parent, run context.Context, err error) *Error {
	var xe *Error
	if errors.As(err, &xe) {
		return xe
	}
	if parent.Err() != nil {
		return newError(ReasonCancelled, err)
	}
	if run.Err() != nil && errors.Is(run.Err(), context.DeadlineExceeded) {
		return newError(ReasonTimeout, err)
	}
	state, msg, detail, ok := pgconn.ServerError(err)
	if !ok {
		if errors.Is(err, context.DeadlineExceeded) {
			return newError(ReasonTimeout, err)
		}
		return newError(ReasonInternal, err)
	}
	x := newError(reasonOf(state), err)
	x.SQLState = state
	x.Value = cleanValue(msg + " " + detail)
	return x
}

func reasonOf(state string) Reason {
	switch state {
	case "42501", "25006":
		return ReasonDenied
	case "57014", "25P03", "25P04", "57P01":
		return ReasonTimeout
	case "53400", "53100", "53200", "54000", "54001":
		return ReasonResource
	case pgschema.CodeBudgetSpent:
		return ReasonBudget
	case pgschema.CodeNotReadable:
		return ReasonNotReady
	}
	return ReasonDatabase
}

// cleanValue cuts what the database said to 200 characters of text that can be shown: a control character is a question mark.
func cleanValue(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == 200 {
			b.WriteString("...")
			break
		}
		if unicode.IsControl(r) || r == utf8.RuneError {
			r = '?'
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
