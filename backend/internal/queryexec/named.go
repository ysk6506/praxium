package queryexec

import (
	"strconv"
	"strings"
)

// Named is a text whose values are written as :name, made into the text the executor sends: each name is a placeholder $n, in the order the
// names first appear (a name used twice is one placeholder). A saved query is written this way (saved-queries.md 2).
type Named struct {
	// SQL is the text with the placeholders. A cast follows each of them when the caller gave a type for the name.
	SQL string
	// Names are the names in the order of the placeholders: Names[0] is $1.
	Names []string
}

// NamedProblem is one thing wrong with a text, where it is (a byte offset into the text) and what.
type NamedProblem struct {
	Offset  int
	Message string
}

// ParseNamed reads the placeholders of a text as the server reads it: a :name outside strings, quoted names, comments and dollar quotes, which
// is not a cast (::) and whose name is written in lower case. castOf says the type a name is cast to ("" casts nothing). A placeholder of
// the database ($1) is a problem: the values of a saved query are named. A text that cannot be cut is one problem.
func ParseNamed(sql string, castOf func(name string) string) (*Named, []NamedProblem) {
	toks, bad := lex(sql)
	if bad != "" {
		return nil, []NamedProblem{{0, bad}}
	}
	var out Named
	var problems []NamedProblem
	var b strings.Builder
	at, index := 0, map[string]int{}
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind == tParam {
			problems = append(problems, NamedProblem{t.start, "write the value as :name, not as $" + t.text})
			continue
		}
		name, end, ok := namedAt(sql, toks, i)
		if !ok {
			continue
		}
		b.WriteString(sql[at:t.start])
		n, seen := index[name]
		if !seen {
			out.Names = append(out.Names, name)
			n = len(out.Names)
			index[name] = n
		}
		b.WriteString("$" + strconv.Itoa(n))
		if cast := castOf(name); cast != "" {
			b.WriteString("::" + cast)
		}
		at = end
		i++ // the word
	}
	b.WriteString(sql[at:])
	out.SQL = b.String()
	return &out, problems
}

// namedAt says whether the token i is the colon of a :name and, if so, the name and where the name ends.
func namedAt(sql string, toks []token, i int) (string, int, bool) {
	t := toks[i]
	if t.kind != tPunct || t.text != ":" || i+1 >= len(toks) {
		return "", 0, false
	}
	next := toks[i+1]
	if next.kind != tWord || next.start != t.end {
		return "", 0, false
	}
	if i > 0 && toks[i-1].kind == tPunct && toks[i-1].text == ":" && toks[i-1].end == t.start {
		return "", 0, false // the second colon of a cast: ::type
	}
	if sql[next.start:next.end] != next.text {
		return "", 0, false // a name with capitals is not a name of a value (a cast to a type reads as a word too)
	}
	return next.text, next.end, true
}

// StarProblems finds the places that take every column of a query: a bare * after SELECT, a comma or DISTINCT, and name.* . A query that takes
// them gives another shape when the model changes (saved-queries.md 2), so a saved query never has one. count(*) is not one.
func StarProblems(sql string) []NamedProblem {
	toks, bad := lex(sql)
	if bad != "" {
		return nil
	}
	var out []NamedProblem
	for i, t := range toks {
		if t.kind != tPunct || t.text != "*" || i == 0 {
			continue
		}
		prev := toks[i-1]
		switch {
		case prev.kind == tWord && (prev.text == "select" || prev.text == "distinct" || prev.text == "all"),
			prev.kind == tPunct && (prev.text == "," || prev.text == "."):
			out = append(out, NamedProblem{t.start, "name the columns: SELECT * gives another shape when the model changes"})
		}
	}
	return out
}
