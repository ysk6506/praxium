package queryexec

import "strings"

// systemName says why a name is refused as one of the system of the database, or an empty text when it is not one: a name that starts with pg_ (the catalogs, the views and
// the functions of the system) and the schema information_schema. The name is the one the screen reads, the same for a bare word and a quoted name: the text of a quoted name
// is the name as it is written, the text of a bare word is folded to the case the server folds it to. Such a name is refused wherever it is written, except in the places
// that the screen reads whole and allows (a call of a function of the list, a type of the list, written with the schema pg_catalog before it).
func systemName(t token) string {
	name := t.text
	switch {
	case strings.HasPrefix(name, "pg_temp"):
		return "the temporary schema is not allowed"
	case strings.HasPrefix(name, "pg_"):
		return "the name " + name + " belongs to the system of the database, which a query does not read"
	case name == "information_schema":
		return "the schema information_schema is not readable"
	}
	return ""
}

// ownSettings are the settings of the run of the query itself, which a query may read by name: the ones the plan of a query sets and the ones the transaction holds. Any
// other setting (the version, the folders, the address) tells about the server and is refused with current_setting.
var ownSettings = map[string]bool{
	"'work_mem'": true, "'max_parallel_workers_per_gather'": true, "'statement_timeout'": true, "'lock_timeout'": true,
	"'transaction_read_only'": true, "'transaction_isolation'": true,
}

// ownSetting says whether the name at i is current_setting called with the plain name of one of the settings of the run: current_setting ( 'work_mem' ).
func ownSetting(toks []token, i int) bool {
	return i+3 < len(toks) && toks[i+1].kind == tPunct && toks[i+1].text == "(" &&
		toks[i+2].kind == tString && ownSettings[toks[i+2].text] && toks[i+3].kind == tPunct && toks[i+3].text == ")"
}

// none is the token that stands where there is no token: it is no name, no punctuation and no text.
var none = token{kind: tNumber}

func isP(t token, p string) bool    { return t.kind == tPunct && t.text == p }
func isBare(t token, w string) bool { return t.kind == tWord && t.text == w }
func isName(t token) bool           { return t.kind == tWord || t.kind == tQuoted }

// subqueryStarts says whether the tokens from i start a query (after any number of opening parentheses), so that the parenthesis before them is not the one of a list of
// joined tables.
func subqueryStarts(toks []token, i int) bool {
	for i < len(toks) && isP(toks[i], "(") {
		i++
	}
	return i < len(toks) && toks[i].kind == tWord && startWords[toks[i].text]
}

// closeOf is the index of the parenthesis that closes the one at open, or -1.
func closeOf(toks []token, open int) int {
	depth := 0
	for j := open; j < len(toks); j++ {
		switch {
		case isP(toks[j], "("):
			depth++
		case isP(toks[j], ")"):
			if depth--; depth == 0 {
				return j
			}
		}
	}
	return -1
}

// chainAt reads the name that starts at i with the names that follow it after dots (schema.table.column) and gives the parts and the index after the last one.
func chainAt(toks []token, i int) ([]token, int) {
	parts := []token{toks[i]}
	j := i + 1
	for j+1 < len(toks) && isP(toks[j], ".") && isName(toks[j+1]) {
		parts = append(parts, toks[j+1])
		j += 2
	}
	return parts, j
}

func dotted(parts []token) string {
	names := make([]string, len(parts))
	for i, p := range parts {
		names[i] = p.text
	}
	return strings.Join(names, ".")
}
