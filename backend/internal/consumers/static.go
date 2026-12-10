package consumers

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// StaticReads works out, from the text of a saved query, which object types and which attributes of them it reads (ADR-0201). A type is read when the
// name of its view (PhysicalServer is physical_server, as the query schema names it) is a word of the text; an attribute of it when the name of the
// attribute is also a word of the text. The words are the names the text writes, plain or in double quotes; strings and comments are not read. It
// is a reading of names and it errs wide: a column of another table that has the name of an attribute counts. A query that names a type and no
// attribute of it reads the type only.
func StaticReads(sql string, reg *model.Registry) []access.TypeRead {
	if reg == nil {
		return nil
	}
	words := wordsOf(sql)
	if len(words) == 0 {
		return nil
	}
	var out []access.TypeRead
	for _, t := range reg.ObjectTypes() {
		if !words[ViewName(t.Name)] {
			continue
		}
		r := access.TypeRead{Type: t.Name}
		for _, p := range reg.EffectiveProperties(t.ID) {
			if words[strings.ToLower(p.Name)] {
				r.Attributes = append(r.Attributes, p.Name)
			}
		}
		sort.Strings(r.Attributes)
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b access.TypeRead) int { return strings.Compare(a.Type, b.Type) })
	return out
}

// NamesIn lists the lower-case names a SQL text writes (the words of the text, plain or in double quotes; strings and comments are not read): what StaticReads
// reads the types and the attributes by, for a reader of the names of the views of the query schema that StaticReads does not know (the edge definitions).
func NamesIn(sql string) map[string]bool { return wordsOf(sql) }

var wordStart = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// ViewName is the name of the view of an object type in the query schema: PhysicalServer is physical_server (the rule of pgschema.TypeViewName; a test
// holds the two together).
func ViewName(typeName string) string {
	return strings.ToLower(wordStart.ReplaceAllString(typeName, "${1}_${2}"))
}

// wordsOf lists the lower-case names a SQL text writes: the words of letters, digits and underscores, and the whole of a double-quoted name. A text in
// single quotes, a dollar-quoted text and the comments are skipped.
func wordsOf(sql string) map[string]bool {
	words := map[string]bool{}
	rs := []rune(sql)
	for i := 0; i < len(rs); {
		i = scanOne(rs, i, words)
	}
	return words
}

// startsWith says whether the two runes at i are a then b.
func startsWith(rs []rune, i int, a, b rune) bool {
	return rs[i] == a && i+1 < len(rs) && rs[i+1] == b
}

// scanOne reads what starts at i, adds the name it holds to words, and gives the index after it.
func scanOne(rs []rune, i int, words map[string]bool) int {
	c := rs[i]
	switch {
	case startsWith(rs, i, '-', '-'):
		return skipLine(rs, i)
	case startsWith(rs, i, '/', '*'):
		return skipBlockComment(rs, i)
	case c == '\'':
		return skipQuoted(rs, i, '\'')
	case c == '"':
		j := skipQuoted(rs, i, '"')
		if j-1 > i+1 {
			words[strings.ToLower(strings.ReplaceAll(string(rs[i+1:j-1]), `""`, `"`))] = true
		}
		return j
	case startsDollar(rs, i):
		return skipDollar(rs, i)
	case isWordRune(c):
		j := i
		for j < len(rs) && isWordRune(rs[j]) {
			j++
		}
		words[strings.ToLower(string(rs[i:j]))] = true
		return j
	}
	return i + 1
}

// startsDollar says whether a dollar-quoted text or a parameter starts at i.
func startsDollar(rs []rune, i int) bool {
	if rs[i] != '$' || i+1 >= len(rs) {
		return false
	}
	return rs[i+1] == '$' || isWordRune(rs[i+1]) && !isDigit(rs[i+1])
}

// skipLine is the index of the end of the line that i is in.
func skipLine(rs []rune, i int) int {
	for i < len(rs) && rs[i] != '\n' {
		i++
	}
	return i
}

// skipBlockComment skips a comment of /* */ that may hold others, and gives the index after it.
func skipBlockComment(rs []rune, i int) int {
	depth := 0
	for i < len(rs) {
		switch {
		case startsWith(rs, i, '/', '*'):
			depth++
			i += 2
		case startsWith(rs, i, '*', '/'):
			depth--
			i += 2
		default:
			i++
		}
		if depth == 0 {
			break
		}
	}
	return i
}

func isWordRune(r rune) bool {
	return r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 127
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

// skipQuoted is the index after the quote that closes the one at i; a doubled quote stays inside.
func skipQuoted(rs []rune, i int, q rune) int {
	for j := i + 1; j < len(rs); j++ {
		if rs[j] == q {
			if j+1 < len(rs) && rs[j+1] == q {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(rs)
}

// skipDollar skips a dollar-quoted text ($tag$ ... $tag$), or the one character of a parameter ($1).
func skipDollar(rs []rune, i int) int {
	j := i + 1
	for j < len(rs) && (isWordRune(rs[j]) && rs[j] != '$') {
		j++
	}
	if j >= len(rs) || rs[j] != '$' {
		return i + 1
	}
	tag := string(rs[i : j+1])
	rest := string(rs[j+1:])
	if k := strings.Index(rest, tag); k >= 0 {
		return j + 1 + len([]rune(rest[:k])) + len([]rune(tag))
	}
	return len(rs)
}
