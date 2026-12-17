package queryexec

import "strings"

// configArity says whether a call of the function has a place for a text search configuration. Whether it does is a matter of the number of arguments, not of what the first
// one looks like: to_tsvector, to_tsquery and the other functions of the list take a configuration first when they have two arguments, ts_headline when it has three or more
// (its two-argument form is a document and a query).
func (w *walker) configArity(name string, end int) bool {
	if !configFunctions[name] {
		return false
	}
	c := closeOf(w.toks, end)
	if c < 0 {
		return false
	}
	args := commaCount(w.toks, end, c) + 1
	return args >= 2 && (name != "ts_headline" || args >= 3)
}

// configArgument judges the first argument of a function that may take a text search configuration. A text constant in that place is one of the configurations of the system, and
// a parameter or a parenthesis (whose value would be taken for a name) is not allowed there; a value that is written with a cast (the cast is judged on its own) is a text and not
// a name.
func (w *walker) configArgument(name string, end int) *Error {
	if !w.configArity(name, end) {
		return nil
	}
	first := w.at(end + 1)
	value := first.kind == tString || first.kind == tParam
	switch {
	case first.kind == tString && isP(w.at(end+2), ",") && searchConfigs[unquoteConfig(first.text)]:
		return nil
	case value && isP(w.at(end+2), ":") && isP(w.at(end+3), ":"):
		return nil
	case value || isP(first, "("):
		return refused("the first argument of " + name + " is a text search configuration or a text, and a constant there must be the name of one of the configurations of the database ('simple', 'english', ...); a parameter or a value in parentheses is not allowed there (write a text with a cast, 'text'::text, when it is a text)")
	}
	return nil
}

// commaCount is how many commas stand between the parentheses at open and c, at the depth of the call.
func commaCount(toks []token, open, c int) int {
	depth, n := 0, 0
	for j := open + 1; j < c; j++ {
		switch {
		case isP(toks[j], "("), isP(toks[j], "["):
			depth++
		case isP(toks[j], ")"), isP(toks[j], "]"):
			depth--
		case depth == 0 && isP(toks[j], ","):
			n++
		}
	}
	return n
}

// unquoteConfig is the name inside a text constant 'english', e'english', $$english$$ or $tag$english$tag$ (and with pg_catalog. before the name), or an empty text for
// any other constant.
func unquoteConfig(lit string) string {
	name := strings.TrimPrefix(constantBody(lit), "pg_catalog.")
	if strings.ContainsAny(name, "'\\\"$") {
		return ""
	}
	return name
}

// constantBody is what stands between the quotes of a text constant of any of the three forms, or an empty text when lit is none of them.
func constantBody(lit string) string {
	if lit == "" {
		return ""
	}
	quoted := func(from int) bool { return len(lit) >= from+1 && lit[from-1] == '\'' && lit[len(lit)-1] == '\'' }
	switch {
	case quoted(1):
		return lit[1 : len(lit)-1]
	case (lit[0] == 'e' || lit[0] == 'E') && quoted(2):
		return lit[2 : len(lit)-1]
	case lit[0] == '$':
		return dollarBody(lit)
	}
	return ""
}

// dollarBody is the body of a constant in dollars ($$body$$, $tag$body$tag$), or an empty text when the constant is not closed by the tag that opens it.
func dollarBody(lit string) string {
	end := strings.IndexByte(lit[1:], '$')
	if end < 0 {
		return ""
	}
	tag := lit[:end+2]
	if len(lit) < 2*len(tag) || !strings.HasSuffix(lit, tag) {
		return ""
	}
	return lit[len(tag) : len(lit)-len(tag)]
}
