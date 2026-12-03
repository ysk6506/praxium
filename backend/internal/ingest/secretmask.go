package ingest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
)

// The values of the open secret of a source, taken out of what an adapter gives out (ADR-0097, ADR-0100, ADR-0157). Every adapter
// that reads with a secret makes its two sets of texts with these functions and takes them out with SecretMask: one set for the rows
// (the data and the natural key) and one for the words a person reads (the events, the exchanges of a preview, the errors). What an
// adapter adds is the list of values it took out of the secret and made of it; the shapes, the lengths and the taking out are here.

// MinMaskBytes is the length under which a value is not taken out of a text. A value of three bytes is a few letters that are in
// nearly every text, and taking them all out would leave nothing to read (ADR-0097).
const MinMaskBytes = 4

// MinRowMaskBytes is the length under which a value is not taken out of a row (ADR-0100). A row is data, and a short value is in the
// data of other rows too; taking it out would change values and keys that hold no secret.
const MinRowMaskBytes = 8

// MaskForms lists the shapes the values of a secret may come back in: as they are, escaped as a query or as a path of an address, in
// base64 (the standard and the URL alphabet, with the padding and without), and inside a JSON text. The result has no value twice,
// none under MinMaskBytes, and the longest first, so that a value that holds another is taken out whole. A shape that is not here
// (hexadecimal, a part of a value, a value cut in pieces, a compressed one) is not found.
func MaskForms(values []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if len(s) >= MinMaskBytes && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, v := range values {
		if len(v) < MinMaskBytes {
			continue
		}
		b := []byte(v)
		add(v)
		add(url.QueryEscape(v))
		add(url.PathEscape(v))
		add(base64.StdEncoding.EncodeToString(b))
		add(base64.RawStdEncoding.EncodeToString(b))
		add(base64.URLEncoding.EncodeToString(b))
		add(base64.RawURLEncoding.EncodeToString(b))
		for _, j := range MaskJSONForms(v) {
			add(j)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// MaskJSONForms are the shapes a value takes inside a JSON text: the way the standard encoder writes it (the quotes, the backslash,
// the control characters and the characters of HTML as \uXXXX escapes) and the way an encoder that leaves the characters of HTML
// as they are writes it.
func MaskJSONForms(v string) []string {
	var out []string
	for _, escapeHTML := range []bool{true, false} {
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(escapeHTML)
		_ = enc.Encode(v) // a text always encodes
		t := strings.TrimSuffix(b.String(), "\n")
		if len(t) >= 2 {
			out = append(out, t[1:len(t)-1])
		}
	}
	return out
}

// RowMaskForms are the texts to take out of the rows: the shapes of the values of the secret's own fields (a password, a token)
// that have MinRowMaskBytes and more. A name (a user name, a client id) is never in it: a row is data, and its key is made of it.
func RowMaskForms(secret []string) []string {
	var long []string
	for _, s := range secret {
		if len(s) >= MinRowMaskBytes {
			long = append(long, s)
		}
	}
	return MaskForms(long)
}

// WideMaskForms are the texts to take out of the words a person reads (the events, the exchanges of a preview, the errors) and to
// look for in a token of a page: the shapes of the values of the secret's own fields and of its names, of MinMaskBytes and more.
func WideMaskForms(secret, names []string) []string {
	return MaskForms(append(append([]string{}, secret...), names...))
}

// SecretMask takes a set of texts out of other texts, each of them replaced by MaskedValue wherever it is. A nil SecretMask takes
// nothing out. It prints as MaskedValue in every way, so that a struct that holds it never shows the texts.
type SecretMask struct{ repl *strings.Replacer }

// NewSecretMask makes the mask of the texts, the longer first, or nil when there are none.
func NewSecretMask(texts []string) *SecretMask {
	pairs := make([]string, 0, 2*len(texts))
	ordered := append([]string(nil), texts...)
	sort.SliceStable(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, s := range ordered {
		if s != "" {
			pairs = append(pairs, s, MaskedValue)
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	r := strings.NewReplacer(pairs...)
	// A replacer builds itself on its first use and keeps the texts it was given until then. Using it now means the texts are never
	// lying in it as they were given for anything that prints the struct that holds it with reflection.
	_ = r.Replace("")
	return &SecretMask{repl: r}
}

// Clean takes the texts out of a text and tells whether there was any.
func (m *SecretMask) Clean(text string) (string, bool) {
	if m == nil || text == "" {
		return text, false
	}
	out := m.repl.Replace(text)
	return out, out != text
}

// CleanRecord takes the texts out of a record a source gave, at every depth, before the record is made into a row, and tells how
// many texts had one. It changes the maps and the arrays of the record, which is the adapter's own. A number that held one becomes
// the text it is.
func (m *SecretMask) CleanRecord(v any) (any, int) {
	if m == nil {
		return v, 0
	}
	n := 0
	return m.cleanAny(v, &n), n
}

func (m *SecretMask) cleanAny(v any, n *int) any {
	switch x := v.(type) {
	case string:
		out, hit := m.Clean(x)
		if hit {
			*n++
		}
		return out
	case json.Number:
		if out, hit := m.Clean(x.String()); hit {
			*n++
			return out
		}
	case map[string]any:
		for k, e := range x {
			x[k] = m.cleanAny(e, n)
		}
	case []any:
		for i, e := range x {
			x[i] = m.cleanAny(e, n)
		}
	}
	return v
}

func (*SecretMask) String() string             { return MaskedValue }
func (*SecretMask) GoString() string           { return MaskedValue }
func (*SecretMask) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, MaskedValue) }

// MarshalText gives MaskedValue, so that no encoder writes the texts.
func (*SecretMask) MarshalText() ([]byte, error) { return []byte(MaskedValue), nil }
