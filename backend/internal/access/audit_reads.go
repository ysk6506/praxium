package access

import (
	"sort"
	"strings"
	"unicode"
)

// What a read touched (ADR-0201). The lines of the reads (mcp_read, rest_read) carry a detail member `reads`: the object types the call read and, for
// each, the attributes whose values it read or asked for. The consumer history is summed from these lines and from the saved queries that were called.
// The names are the names of the model (a type, an attribute), never a value, a filter value or an id of an object.

// TypeRead is one object type a read touched, with the attributes of it that the read used.
type TypeRead struct {
	Type       string
	Attributes []string
}

// The bounds of the `reads` of one line: a read that touches more is cut, so that a line stays small whatever a caller asks for.
const (
	MaxReadTypes = 50
	MaxReadAttrs = 100
	maxReadName  = 120
)

// ReadsKey is the name of the member of the detail that holds the reads.
const ReadsKey = "reads"

// ReadsDetail is the value of the member `reads` of a line: a list of {type, attributes}, sorted by type, each name once, the names clean and cut. A
// name with a control character is left out (it is not a name of the model). It is nil when nothing was read.
func ReadsDetail(reads []TypeRead) []any {
	byType := map[string]map[string]bool{}
	for _, r := range reads {
		t := cleanName(r.Type)
		if t == "" {
			continue
		}
		if byType[t] == nil {
			if len(byType) == MaxReadTypes {
				continue
			}
			byType[t] = map[string]bool{}
		}
		for _, a := range r.Attributes {
			if a = cleanName(a); a != "" && len(byType[t]) < MaxReadAttrs {
				byType[t][a] = true
			}
		}
	}
	if len(byType) == 0 {
		return nil
	}
	types := make([]string, 0, len(byType))
	for t := range byType {
		types = append(types, t)
	}
	sort.Strings(types)
	out := make([]any, 0, len(types))
	for _, t := range types {
		attrs := make([]string, 0, len(byType[t]))
		for a := range byType[t] {
			attrs = append(attrs, a)
		}
		sort.Strings(attrs)
		out = append(out, map[string]any{"type": t, "attributes": attrs})
	}
	return out
}

func cleanName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return ""
	}
	if r := []rune(s); len(r) > maxReadName {
		s = string(r[:maxReadName])
	}
	return s
}

// ParseReads reads the `reads` of a line back: from the Go values a writer gave (MemoryAuditLog keeps them) or from the JSON the database kept. What
// is not of the shape is skipped.
func ParseReads(detail map[string]any) []TypeRead {
	var list []any
	switch v := detail[ReadsKey].(type) {
	case []any:
		list = v
	case []map[string]any:
		for _, m := range v {
			list = append(list, m)
		}
	}
	var out []TypeRead
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		t, _ := m["type"].(string)
		if t == "" {
			continue
		}
		r := TypeRead{Type: t}
		switch as := m["attributes"].(type) {
		case []string:
			r.Attributes = append(r.Attributes, as...)
		case []any:
			for _, a := range as {
				if s, ok := a.(string); ok && s != "" {
					r.Attributes = append(r.Attributes, s)
				}
			}
		}
		out = append(out, r)
	}
	return out
}
