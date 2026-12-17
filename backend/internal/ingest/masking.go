package ingest

import (
	"net/url"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// MaskedValue stands where a value was left out.
const MaskedValue = "***"

// sensitiveNames are the words that make a field name a secret's (sources-and-adapters.md 12, REQ-491). "key" alone is not
// one: a column called key is common and means nothing secret.
var sensitiveNames = []string{"password", "passwd", "secret", "token", "api_key", "apikey", "authorization", "credential"}

// SensitiveName tells whether a field name says its value is a secret: it has one of the words, in any case.
func SensitiveName(name string) bool {
	lower := strings.ToLower(name)
	for _, w := range sensitiveNames {
		if strings.Contains(lower, w) {
			return true
		}
	}
	return false
}

// MaskSample returns a copy of a value decoded from JSON in which the value of every object field with a sensitive name
// is left out, at any depth, and tells whether any was. The value it was given is not changed.
func MaskSample(v any) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		masked := false
		for k, e := range x {
			if SensitiveName(k) {
				out[k], masked = MaskedValue, true
				continue
			}
			m, was := MaskSample(e)
			out[k], masked = m, masked || was
		}
		return out, masked
	case []any:
		out := make([]any, len(x))
		masked := false
		for i, e := range x {
			m, was := MaskSample(e)
			out[i], masked = m, masked || was
		}
		return out, masked
	}
	return v, false
}

// MaskPage returns a copy of a page whose rows have the value of a column with a sensitive name left out, and tells
// whether any was. A sample for a person is made from it.
func MaskPage(p Page) (Page, bool) {
	masked := false
	rows := make([]Row, len(p.Rows))
	for i, r := range p.Rows {
		f := make(map[string]string, len(r.Fields))
		for k, v := range r.Fields {
			if SensitiveName(k) && v != "" {
				v, masked = MaskedValue, true
			}
			f[k] = v
		}
		r.Fields = f
		rows[i] = r
	}
	p.Rows = rows
	return p, masked
}

// ColumnShown says whether the values of a column may be given in a sample of the dataset (ADR-0213). The definition says how sensitive each column is
// (Column.Sensitivity); only the columns it declares open are shown, and a column with a secret's name is never shown. A column the definition does not
// declare is open, as the definition itself says, unless the dataset sorts its columns at all (some column declares a sensitivity): the author has begun
// to say which columns may be read, and a column left out of that is one nobody judged, so it is left out of the sample as well. A definition that says
// nothing of any column is a draft, and its columns are shown so that a person can read them to sort them.
func (d Dataset) ColumnShown(name string) bool {
	return d.ColumnMask(name, model.SensitivityOpen) == ""
}

// The reasons a column is left out of what is shown (ColumnMask).
const (
	// MaskSecretName is a column whose name says its values are secrets (SensitiveName): never shown, whoever reads.
	MaskSecretName = "secret_name"
	// MaskAboveLimit is a column whose declared sensitivity is above what the reader may read.
	MaskAboveLimit = "sensitivity_above_limit"
	// MaskUndeclared is a column no declaration judged, in a dataset that judges some: it is left out until its sensitivity is said.
	MaskUndeclared = "undeclared_column"
)

// ColumnMask says why the values of a column are left out for a reader who may read up to the sensitivity ceiling, or "" when they are shown. It is the rule
// of ColumnShown for the reader of the lowest level: the sample of a source is shown to the caller of that level, the raw records to the one whose grants
// say more (ADR-0256).
func (d Dataset) ColumnMask(name string, ceiling model.Sensitivity) string {
	if SensitiveName(name) {
		return MaskSecretName
	}
	sorted := false
	for _, c := range d.Columns {
		if c.Sensitivity != "" {
			sorted = true
		}
		if c.Name == name && c.Sensitivity != "" {
			if sensitivityRank(model.Sensitivity(c.Sensitivity)) <= sensitivityRank(ceiling) {
				return ""
			}
			return MaskAboveLimit
		}
	}
	if sorted {
		return MaskUndeclared
	}
	return ""
}

func sensitivityRank(s model.Sensitivity) int {
	switch s {
	case model.SensitivityConfidential:
		return 2
	case model.SensitivityRestricted:
		return 1
	}
	return 0
}

// MaskDeclared leaves out, in the rows of a sample, the value of every column that ColumnShown does not show, and tells whether any was. The rows are
// changed in place: they are the sample's own copy.
func MaskDeclared(ds Dataset, rows []map[string]string) bool {
	masked := false
	shown := map[string]bool{}
	for _, r := range rows {
		for k, v := range r {
			ok, known := shown[k]
			if !known {
				ok = ds.ColumnShown(k)
				shown[k] = ok
			}
			if !ok && v != "" {
				r[k], masked = MaskedValue, true
			}
		}
	}
	return masked
}

// MaskText takes the values of secrets out of a text: each of them, wherever it is, is replaced. It is the second wall,
// for the sentence of a server that repeats a token it was given; the first is that the text is never made from such a
// sentence. The longer values go first, so that a value that holds another is taken out whole.
func MaskText(text string, secrets ...string) string {
	vals := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if s != "" {
			vals = append(vals, s)
		}
	}
	sort.SliceStable(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	for _, s := range vals {
		text = strings.ReplaceAll(text, s, MaskedValue)
	}
	return text
}

// NameValue is a header or a query parameter as a person sees it in a record of an exchange: the name, and the value
// unless it is one the person may not see.
type NameValue struct {
	Name   string `json:"name"`
	Value  string `json:"value,omitempty"`
	Masked bool   `json:"masked,omitempty"`
}

// shownHeaders are the response headers whose values are shown; the value of every other header is left out.
var shownHeaders = []string{"content-type", "content-length", "retry-after"}

// MaskHeaders lists the headers of a response by name, in name order, with the value only of those that are shown. A
// value that is left out is marked, so that a person sees that the header was there.
func MaskHeaders(h map[string][]string) []NameValue {
	out := make([]NameValue, 0, len(h))
	for name, vals := range h {
		nv := NameValue{Name: name}
		if lower := strings.ToLower(name); containsString(shownHeaders, lower) {
			nv.Value = strings.Join(vals, ", ")
		} else {
			nv.Masked = true
		}
		out = append(out, nv)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// MaskServerURL writes an address the server gave (the next page, a Link header) without what may sign it: no user and
// no fragment, and the value of each query parameter left out. A server signs an address with its query.
func MaskServerURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(an address that cannot be read)"
	}
	u.User, u.Fragment, u.RawFragment = nil, "", ""
	q := u.Query()
	names := make([]string, 0, len(q))
	for k := range q {
		names = append(names, k)
	}
	sort.Strings(names)
	for i, k := range names {
		names[i] = url.QueryEscape(k) + "=" + MaskedValue
	}
	u.RawQuery = strings.Join(names, "&")
	return u.String()
}
