package ingest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The cause of a failure is kept without the secrets and within its length (ADR-0238).

// [REQ-1420] [REQ-1421]
func TestCauseTextTakesTheSecretsOutOfTheWordsOfAnError(t *testing.T) {
	cases := []struct {
		name, words string
		secret      string
	}{
		{"a user and a password in an address", "dial postgres://svc:hunter2-pass@db.example.test:5432/app failed", "hunter2-pass"},
		{"an authorization header", "request failed: Authorization: Bearer abcdef123456 was refused", "abcdef123456"},
		{"a bearer value", "the server said: invalid token Bearer tok_live_9f8e7d6c5b", "tok_live_9f8e7d6c5b"},
		{"a password key", "connect failed: host=db.example.test user=svc password='p w d 99' sslmode=require", "p w d 99"},
		{"a json key", `body {"client_secret":"cs-77aa88bb","scope":"read"} was refused`, "cs-77aa88bb"},
		{"a query value", "GET https://api.example.test/v1/items?api_key=k-12345678&page=2 answered 401", "k-12345678"},
		{"a jwt", "token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4In0.c2lnbmF0dXJl was refused", "eyJhbGciOiJIUzI1NiJ9"},
	}
	for _, c := range cases {
		got := CauseText(errors.New(c.words))
		if strings.Contains(got, c.secret) || !strings.Contains(got, MaskedValue) {
			t.Errorf("%s: the cause is %q", c.name, got)
		}
	}
}

// [REQ-1420] [REQ-1421]
func TestCauseTextTakesOutTheValuesOfTheSecretsTheErrorKnowsEvenWhereNoShapeSaysSecret(t *testing.T) {
	token := "Zx9-opaque-value-4411"
	mask := NewSecretMask(WideMaskForms([]string{token}, nil))
	// the other side answers with what it was sent, in plain words
	err := WithCauseMask(kernel.Errorf(kernel.CodeInternal, "the server said that %s is not a value it knows, and that %s is no good", token, token), mask)
	got := CauseText(err)
	if strings.Contains(got, token) || !strings.Contains(got, "is not a value it knows") {
		t.Errorf("the cause is %q", got)
	}
	// the mask is no part of the words, and the error is still the error under it
	if !errors.Is(err, errors.Unwrap(err)) || strings.Contains(err.Error(), "***") {
		t.Errorf("the error changed: %v", err)
	}
	if WithCauseMask(nil, mask) != nil {
		t.Error("a nil error is not an error")
	}
}

// [REQ-1420]
func TestCauseTextGivesTheMessageOfASourceErrorAndNeverItsDetail(t *testing.T) {
	se := NewSourceError(SrcAuthFailed, "the source refused the credentials", errors.New("password=under-the-error")).WithDetail("the server said hunter2")
	got := CauseText(se)
	if got != "the source refused the credentials" {
		t.Errorf("the cause is %q", got)
	}
	if CauseText(nil) != "" {
		t.Error("no error has no cause")
	}
}

// [REQ-1420]
func TestCauseTextIsOneLineCutAtTheLimitAtACharacter(t *testing.T) {
	long := "원인\n" + strings.Repeat("가나다라 ", 200)
	got := CauseText(errors.New(long))
	if n := utf8.RuneCountInString(got); n != MaxCauseRunes || !strings.HasSuffix(got, "...") || strings.ContainsAny(got, "\n\t") || !utf8.ValidString(got) {
		t.Errorf("the cause has %d characters: %q", n, got)
	}
	if got := CleanCause("a\x00b\r\nc"); got != "a b c" {
		t.Errorf("control characters came out as %q", got)
	}
}

// [REQ-1420] [REQ-1421]
func TestAFailedRunKeepsTheCauseOfItsErrorWithoutTheSecretsAndOutOfItsEnd(t *testing.T) {
	token := "Qq7-run-token-0042"
	mask := NewSecretMask(WideMaskForms([]string{token}, nil))
	k := flwKitOf(t)
	k.f.fail["Begin:objects"] = []error{WithCauseMask(kernel.Errorf(kernel.CodeInternal, "the rebuild failed: %s was sent back at https://u:pw-9876@h.example.test/x", token), mask)}
	res, err := flwGo(k, context.Background(), nil)
	if err != nil || res.End.Stage != RunFailed {
		t.Fatalf("the run came out as %+v: %v", res, err)
	}
	for _, text := range []string{res.Cause, k.f.end.Cause} {
		if !strings.Contains(text, "the rebuild failed") || strings.Contains(text, token) || strings.Contains(text, "pw-9876") {
			t.Errorf("the cause is %q", text)
		}
	}
	if res.End.Cause != "" || strings.Contains(res.End.Reason, "rebuild") {
		t.Errorf("the end repeats the words: %+v", res.End)
	}
}
