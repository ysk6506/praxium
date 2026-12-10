package falkorsink

import (
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The reading of the literals of Cypher that the client writes in front of a query, for the fake FalkorDB.

// parseParams reads the "CYPHER name=literal ... " that starts a query, and gives the parameters and the rest.
func parseParams(text string) (map[string]any, string, error) {
	params := map[string]any{}
	rest, ok := strings.CutPrefix(text, "CYPHER ")
	if !ok {
		return params, text, nil
	}
	p := &litParser{s: rest}
	for {
		start := p.i
		name := p.ident()
		if name == "" || p.peek() != '=' {
			return params, rest[start:], nil
		}
		p.i++
		v, err := p.value()
		if err != nil {
			return nil, "", err
		}
		params[name] = v
		for p.peek() == ' ' {
			p.i++
		}
	}
}

type litParser struct {
	s string
	i int
}

func (p *litParser) peek() byte {
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}

func (p *litParser) ident() string {
	start := p.i
	for p.i < len(p.s) && (p.s[p.i] == '_' || p.s[p.i] >= 'a' && p.s[p.i] <= 'z' || p.s[p.i] >= 'A' && p.s[p.i] <= 'Z' || p.s[p.i] >= '0' && p.s[p.i] <= '9') {
		p.i++
	}
	return p.s[start:p.i]
}

func (p *litParser) value() (any, error) {
	switch p.peek() {
	case '"':
		return p.str()
	case '[':
		return p.list()
	case '{':
		return p.object()
	}
	return p.word()
}

func (p *litParser) list() (any, error) {
	p.i++
	out := []any{}
	for p.peek() != ']' {
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		if p.peek() == ',' {
			p.i++
		}
	}
	p.i++
	return out, nil
}

func (p *litParser) object() (any, error) {
	p.i++
	out := map[string]any{}
	for p.peek() != '}' {
		if p.peek() != '`' {
			return nil, errors.New("a key of a map is not in backticks")
		}
		end := strings.IndexByte(p.s[p.i+1:], '`')
		if end < 0 {
			return nil, errors.New("a key of a map is not closed")
		}
		key := p.s[p.i+1 : p.i+1+end]
		p.i += end + 2
		if p.peek() != ':' {
			return nil, errors.New("a key of a map has no value")
		}
		p.i++
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		out[key] = v
		if p.peek() == ',' {
			p.i++
		}
	}
	p.i++
	return out, nil
}

// word reads null, true, false or a number.
func (p *litParser) word() (any, error) {
	start := p.i
	for p.i < len(p.s) && strings.IndexByte(",]} ", p.s[p.i]) < 0 {
		p.i++
	}
	switch w := p.s[start:p.i]; w {
	case "null":
		return nil, nil
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return literalNumber(w)
	}
}

// The numbers a server reads as literals. An integer is digits only and has to fit in 64 bits; a float has a point with digits on both
// sides or an exponent (a minus sign only: a plus is not in the grammar), and is finite. Text that is not one of the two (NaN, Infinity,
// a number that is not in this form) is an error, as it is for the server; so the tests see a number written as an integer where a float
// was meant, and a number that does not fit.
var (
	reIntLit   = regexp.MustCompile(`^-?[0-9]+$`)
	reFloatLit = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE]-?[0-9]+)?$`)
)

func literalNumber(w string) (any, error) {
	if reIntLit.MatchString(w) {
		n, err := strconv.ParseInt(w, 10, 64)
		if err != nil {
			return nil, errors.New("an integer literal that does not fit in 64 bits: " + w)
		}
		return n, nil
	}
	if reFloatLit.MatchString(w) {
		x, err := strconv.ParseFloat(w, 64)
		if err != nil || math.IsInf(x, 0) {
			return nil, errors.New("a float literal that does not fit: " + w)
		}
		return x, nil
	}
	return nil, errors.New("not a literal: " + w)
}

func (p *litParser) str() (string, error) {
	p.i++
	var b strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch {
		case c == '"':
			p.i++
			return b.String(), nil
		case c == '\\' && p.i+1 < len(p.s):
			p.i++
			switch e := p.s[p.i]; e {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				n, err := strconv.ParseUint(p.s[p.i+1:min(p.i+5, len(p.s))], 16, 32)
				if err != nil {
					return "", errors.New("a bad \\u escape")
				}
				b.WriteRune(rune(n))
				p.i += 4
			default:
				b.WriteByte(e)
			}
			p.i++
		default:
			r, n := utf8.DecodeRuneInString(p.s[p.i:])
			b.WriteRune(r)
			p.i += n
		}
	}
	return "", errors.New("a string is not closed")
}
