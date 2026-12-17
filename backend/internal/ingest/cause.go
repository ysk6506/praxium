package ingest

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The cause of a failure as the run record, the server log and the API keep it (ADR-0238). One function makes the text, so that the
// taking out of the secrets and the length are decided in one place and every place that keeps a cause keeps the same text.

// MaxCauseRunes is the most characters a cause holds. A longer text is cut at a character and ends with "...".
const MaxCauseRunes = 300

// MaxLineSamples is how many lines of a dataset that could not be read a run report names (the count of them is kept whole).
const MaxLineSamples = 10

// maskedError is an error that knows the values of the secrets of the source it came from. The words are the error's own; the mask is
// for CauseText alone.
type maskedError struct {
	err  error
	mask *SecretMask
}

func (e *maskedError) Error() string { return e.err.Error() }
func (e *maskedError) Unwrap() error { return e.err }

// WithCauseMask returns the error with the texts of the secrets its source opened, so that CauseText finds those very values in its words
// (a server may answer with what it was sent) before it looks for the shapes of a secret. An adapter calls it with the mask for the words
// a person reads (WideMaskForms). A nil error or a nil mask gives the error as it is.
func WithCauseMask(err error, mask *SecretMask) error {
	if err == nil || mask == nil {
		return err
	}
	return &maskedError{err: err, mask: mask}
}

var (
	causeURLUser  = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^\s/@]*@`)
	causeHeader   = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|cookie|set-cookie|x-api-key|x-auth-token)(\s*[:=]\s*)[^\r\n]*`)
	causeScheme   = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{6,}`)
	causeJWT      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
	causeKeyValue = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:` + causeNames() + `)[A-Za-z0-9_.-]*)(["']?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;&"']+)`)
)

// causeNames are the words that make a name a secret's: the ones SensitiveName knows, and the names of a DSN and of a key.
func causeNames() string {
	names := append([]string{}, sensitiveNames...)
	names = append(names, "pwd", "dsn", "private_key", "access_key", "client_secret", "connection_string")
	for i, n := range names {
		names[i] = regexp.QuoteMeta(n)
	}
	return strings.Join(names, "|")
}

// CauseText is the cause of an error as a text a person who investigates may read and a record may keep: the values of the secrets the error
// knows (WithCauseMask) are taken out first, then the shapes of one (the user part of an address, a header that authenticates, a bearer
// value, a JWT, a value of a name like password or token), the control characters become spaces, and the text is cut at MaxCauseRunes. A
// SourceError gives its message and its finer cause (the sub-code, host:port, status; ADR-0250) and never its detail or the error under it. A nil error gives an empty text. The text can hold words of
// the source that are not secrets (a key, a column), which is why the API shows it to a caller who reads the whole KG alone.
func CauseText(err error) string {
	if err == nil {
		return ""
	}
	var text string
	if se, ok := SourceErrorOf(err); ok {
		text = se.Message + se.CauseSuffix()
	} else {
		text = err.Error()
	}
	var me *maskedError
	if errors.As(err, &me) {
		text, _ = me.mask.Clean(text)
	}
	return CleanCause(text)
}

// CleanCause is CauseText for a text: the shapes of a secret taken out, one line, cut at MaxCauseRunes.
func CleanCause(text string) string {
	text = causeURLUser.ReplaceAllString(text, "${1}"+MaskedValue+"@")
	text = causeHeader.ReplaceAllString(text, "${1}${2}"+MaskedValue)
	text = causeScheme.ReplaceAllString(text, "${1} "+MaskedValue)
	text = causeJWT.ReplaceAllString(text, MaskedValue)
	text = causeKeyValue.ReplaceAllString(text, "${1}${2}"+MaskedValue)
	return clipCause(oneLine(text))
}

// oneLine turns every run of white space and control characters into one space.
func oneLine(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == utf8.RuneError {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func clipCause(s string) string {
	if utf8.RuneCountInString(s) <= MaxCauseRunes {
		return s
	}
	r := []rune(s)
	return string(r[:MaxCauseRunes-3]) + "..."
}

// LineSample is a line of a dataset that could not become a row, with what the parser found: the report of a run names the first MaxLineSamples
// of them for each dataset. A line has no record, so it cannot be a line of record_problem (ADR-0238). Code is the parser's reason without the
// words that follow it (natural_key_empty), which a screen may translate; Text is all of them.
type LineSample struct {
	Kind   string `json:"kind"`
	Line   int    `json:"line"`
	Where  string `json:"where,omitempty"`
	Column string `json:"column,omitempty"`
	Code   string `json:"code"`
	Text   string `json:"text"`
}

// LineSamples are the samples of a dataset as the report gives them: Shown says whether the caller may read them, Count how many the run kept
// (at most MaxLineSamples; how many lines there were is the dataset's unreadable), and Items the samples, empty when they are not shown.
type LineSamples struct {
	Shown bool         `json:"shown"`
	Count int          `json:"count"`
	Items []LineSample `json:"items"`
}

// SamplesOf is the samples of a dataset for a report; nil when the run kept none, which the report leaves out.
func SamplesOf(items []LineSample) *LineSamples {
	if len(items) == 0 {
		return nil
	}
	return &LineSamples{Shown: true, Count: len(items), Items: items}
}

// LineSampleOf is the sample of a problem about a line, its words taken out of the shapes of a secret and cut.
func LineSampleOf(p StageProblem) LineSample {
	code, _, _ := strings.Cut(p.Reason, ":")
	return LineSample{Kind: p.Kind, Line: p.Line, Where: CleanCause(p.Where), Column: CleanCause(p.Column), Code: CleanCause(code), Text: CleanCause(p.Reason)}
}
