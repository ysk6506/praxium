package queryexec

import "strings"

type tokKind int

const (
	tWord   tokKind = iota // a bare word, lower-cased
	tQuoted                // a quoted name, as it is written
	tString                // a string constant of any kind
	tNumber
	tParam // $1
	tPunct
)

type token struct {
	kind       tokKind
	text       string
	start, end int // the bytes of the text the token covers
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}
func isDigit(c byte) bool      { return c >= '0' && c <= '9' }
func isIdentStart(c byte) bool { return c == '_' || c >= 0x80 || (c|0x20 >= 'a' && c|0x20 <= 'z') }
func isIdentCont(c byte) bool  { return isIdentStart(c) || isDigit(c) || c == '$' }

// lexer holds the text being cut and the tokens found so far. Each method reads one kind of token that starts at i and says where the
// next one starts, or why the text cannot be cut.
type lexer struct {
	sql string
	out []token
}

// lex cuts a text into tokens as the server would read it. A text it cannot cut (an end of file in a string, a comment or a quoted name;
// a NUL byte; a Unicode escape form, whose text the screen cannot read by eye) is an error.
func lex(sql string) ([]token, string) {
	lx := &lexer{sql: sql}
	for i := 0; i < len(sql); {
		next, bad := lx.step(i)
		if bad != "" {
			return nil, bad
		}
		i = next
	}
	return lx.out, ""
}

func (lx *lexer) add(kind tokKind, text string, start, end int) {
	lx.out = append(lx.out, token{kind, text, start, end})
}

// at says whether the two bytes at i are the pair.
func (lx *lexer) at(i int, pair string) bool {
	return i+1 < len(lx.sql) && lx.sql[i] == pair[0] && lx.sql[i+1] == pair[1]
}

func (lx *lexer) numberStarts(i int) bool {
	c := lx.sql[i]
	return isDigit(c) || (c == '.' && i+1 < len(lx.sql) && isDigit(lx.sql[i+1]))
}

func (lx *lexer) step(i int) (int, string) {
	c := lx.sql[i]
	switch {
	case c == 0:
		return i, "a NUL byte is not text"
	case isSpace(c):
		return i + 1, ""
	case lx.at(i, "--"):
		return lx.lineComment(i), ""
	case lx.at(i, "/*"):
		return lx.blockComment(i)
	case c == '\'':
		return lx.plainString(i)
	case c == '"':
		return lx.quotedName(i)
	case c == '$':
		return lx.dollar(i)
	case isIdentStart(c):
		return lx.word(i)
	case lx.numberStarts(i):
		return lx.number(i), ""
	}
	lx.add(tPunct, string(c), i, i+1)
	return i + 1, ""
}

func (lx *lexer) lineComment(i int) int {
	for i < len(lx.sql) && lx.sql[i] != '\n' && lx.sql[i] != '\r' {
		i++
	}
	return i
}

// blockComment reads a comment that may hold comments, as the server does.
func (lx *lexer) blockComment(i int) (int, string) {
	depth := 1
	i += 2
	for i < len(lx.sql) && depth > 0 {
		switch {
		case lx.at(i, "/*"):
			depth++
			i += 2
		case lx.at(i, "*/"):
			depth--
			i += 2
		default:
			i++
		}
	}
	if depth > 0 {
		return i, "a comment is not closed"
	}
	return i, ""
}

func (lx *lexer) plainString(i int) (int, string) {
	end, ok := scanString(lx.sql, i, false)
	if !ok {
		return i, "a string is not closed"
	}
	lx.add(tString, lx.sql[i:end], i, end)
	return end, ""
}

func (lx *lexer) quotedName(i int) (int, string) {
	sql := lx.sql
	var name strings.Builder
	j := i + 1
	for {
		if j >= len(sql) {
			return i, "a quoted name is not closed"
		}
		if sql[j] == '"' {
			if j+1 < len(sql) && sql[j+1] == '"' {
				name.WriteByte('"')
				j += 2
				continue
			}
			break
		}
		name.WriteByte(sql[j])
		j++
	}
	lx.add(tQuoted, name.String(), i, j+1)
	return j + 1, ""
}

// dollar reads $1, a dollar-quoted string ($$...$$ or $tag$...$tag$) or a lone dollar sign.
func (lx *lexer) dollar(i int) (int, string) {
	sql, n := lx.sql, len(lx.sql)
	if i+1 < n && isDigit(sql[i+1]) {
		j := i + 1
		for j < n && isDigit(sql[j]) {
			j++
		}
		lx.add(tParam, sql[i+1:j], i, j)
		return j, ""
	}
	j := i + 1
	for j < n && (isIdentStart(sql[j]) || isDigit(sql[j])) {
		j++
	}
	if j < n && sql[j] == '$' {
		return lx.dollarQuote(i, j)
	}
	lx.add(tPunct, "$", i, i+1)
	return i + 1, ""
}

// dollarQuote reads the string whose opening tag is sql[i:j+1].
func (lx *lexer) dollarQuote(i, j int) (int, string) {
	tag := lx.sql[i : j+1]
	closing := strings.Index(lx.sql[j+1:], tag)
	if closing < 0 {
		return i, "a dollar-quoted string is not closed"
	}
	end := j + 1 + closing + len(tag)
	lx.add(tString, lx.sql[i:end], i, end)
	return end, ""
}

// word reads a bare word, or the string it introduces (E'..', B'..', X'..', N'..').
func (lx *lexer) word(i int) (int, string) {
	j := i
	for j < len(lx.sql) && isIdentCont(lx.sql[j]) {
		j++
	}
	word := lowerASCII(lx.sql[i:j])
	if lx.quoteFollows(j) && (word == "e" || word == "b" || word == "x" || word == "n") {
		end, ok := scanString(lx.sql, j, word == "e")
		if !ok {
			return i, "a string is not closed"
		}
		lx.add(tString, lx.sql[i:end], i, end)
		return end, ""
	}
	if word == "u" && lx.unicodeEscapeFollows(j) {
		return i, "a Unicode escape string or name is not accepted"
	}
	lx.add(tWord, word, i, j)
	return j, ""
}

func (lx *lexer) quoteFollows(j int) bool { return j < len(lx.sql) && lx.sql[j] == '\'' }

// unicodeEscapeFollows says whether U& and a quote stand at j: the form U&'..' or U&".." .
func (lx *lexer) unicodeEscapeFollows(j int) bool {
	return j+1 < len(lx.sql) && lx.sql[j] == '&' && (lx.sql[j+1] == '\'' || lx.sql[j+1] == '"')
}

func (lx *lexer) number(i int) int {
	j := i + 1
	for j < len(lx.sql) && (isIdentCont(lx.sql[j]) || lx.sql[j] == '.') {
		j++
	}
	lx.add(tNumber, lx.sql[i:j], i, j)
	return j
}

// scanString reads the string whose opening quote is at i and says where it ends. In an escape string (E'...') a backslash takes the
// next byte; in every other string only a doubled quote is an escape, as it is when standard_conforming_strings is on, which the
// user cannot change.
func scanString(sql string, i int, escape bool) (int, bool) {
	n := len(sql)
	for j := i + 1; j < n; j++ {
		switch {
		case escape && sql[j] == '\\':
			j++
		case sql[j] == '\'':
			if j+1 < n && sql[j+1] == '\'' {
				j++
				continue
			}
			return j + 1, true
		}
	}
	return 0, false
}

// lowerASCII folds the letters A to Z, as the server folds a bare name: a letter outside ASCII is not folded, so a bare word is the name the server reads and not a
// name that a Unicode lower case turns into another.
func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
