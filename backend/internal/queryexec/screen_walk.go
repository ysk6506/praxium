package queryexec

import (
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// frame is one pair of parentheses that is open.
type frame struct {
	from    bool // a list of tables is open here: a comma starts the next table
	fn      bool // the parentheses of a call of a function: a FROM in them is part of its syntax (EXTRACT(x FROM y))
	cast    bool // the parentheses of CAST: the type stands after its AS
	castSet bool // the AS of the CAST was read
}

// walker goes over the tokens once. It knows only as much of the grammar as a name needs to be judged where it stands: whether it is called (a function), cast to
// (a type), or stands where a table is named.
type walker struct {
	s      *Screened
	toks   []token
	nargs  int
	frames []frame
	rel    bool         // the next name stands where a table is named
	inRel  bool         // the name being read stands where a table is named
	open   frame        // what the next opening parenthesis is
	typed  map[int]bool // the tokens that are the types of a list of columns, which are judged where the list is read
}

func (w *walker) top() *frame { return &w.frames[len(w.frames)-1] }

func (w *walker) at(i int) token {
	if i < 0 || i >= len(w.toks) {
		return none
	}
	return w.toks[i]
}

// step reads the token at i and gives the index of the next one to read.
func (w *walker) step(i int) (int, *Error) {
	t := w.toks[i]
	if !isName(t) && !isP(t, "(") {
		w.rel = false
	}
	switch t.kind {
	case tPunct:
		return w.punct(i)
	case tParam:
		return i + 1, checkParam(t, w.nargs)
	case tWord, tQuoted:
		return w.name(i)
	}
	return i + 1, nil
}

func (w *walker) punct(i int) (int, *Error) {
	switch w.toks[i].text {
	case ";":
		return i + 1, refused("more than one statement")
	case "(":
		w.openParen(i)
	case ")":
		return i + 1, w.closeParen()
	case ",":
		w.rel = w.top().from
	case ":":
		if isP(w.at(i+1), ":") {
			return w.typeAt(i + 2)
		}
	}
	return i + 1, nil
}

func (w *walker) openParen(i int) {
	f := w.open
	w.open = frame{}
	if w.rel {
		if subqueryStarts(w.toks, i+1) {
			w.rel = false
		} else {
			f.from = true // a list of joined tables in parentheses: its first name stands where a table is named
		}
	}
	w.frames = append(w.frames, f)
}

func (w *walker) closeParen() *Error {
	if len(w.frames) == 1 {
		return refused("a closing parenthesis has no opening one")
	}
	w.frames = w.frames[:len(w.frames)-1]
	w.rel = false
	return nil
}

// name reads a name, and the names that follow it after dots, where the name is not itself after a dot.
func (w *walker) name(i int) (int, *Error) {
	t := w.toks[i]
	rel := w.rel
	w.rel, w.inRel = false, rel
	if isP(w.at(i-1), ".") {
		return i + 1, w.field(i)
	}
	if w.typed[i] {
		return w.typeAt(i)
	}
	if t.kind == tWord {
		if next, done, err := w.keyword(i, rel); done || err != nil {
			return next, err
		}
	}
	parts, end := chainAt(w.toks, i)
	switch nx := w.at(end); {
	case isP(nx, "("):
		return end, w.call(parts, end)
	case nx.kind == tString:
		return end, w.typedConstant(parts)
	case isBare(w.at(i-1), "collate") && len(parts) > 1:
		return end, refused("the collation " + dotted(parts) + " is named with a schema; a query writes the plain name of a collation")
	}
	return end, w.reference(parts, rel)
}

// field is a name after a dot that a name before it did not take (the field of a value in parentheses).
func (w *walker) field(i int) *Error {
	if why := systemName(w.toks[i]); why != "" {
		return refused(why)
	}
	if isP(w.at(i+1), "(") {
		return w.unknownFunction(w.toks[i])
	}
	return nil
}

// keyword notes what a word of the language says of where the names after it stand. done is true when the word and what it governs are read.
func (w *walker) keyword(i int, rel bool) (next int, done bool, err *Error) {
	word := w.toks[i].text
	if forbiddenWords[word] {
		return i + 1, true, refused("the word " + word + " is not allowed")
	}
	switch word {
	case "from":
		if !isBare(w.at(i-1), "distinct") && !w.top().fn {
			w.top().from, w.rel = true, true
		}
	case "join":
		w.top().from, w.rel = true, true
	case "table", "only":
		w.rel = true
	case "lateral":
		w.rel = rel
	case "where", "group", "having", "window", "order", "limit", "offset", "fetch", "union", "intersect", "except", "for", "select":
		w.top().from = false
	case "as":
		next, err = w.asWord(i)
		return next, err != nil || next != i+1, err
	case "tablesample":
		return i + 1, true, refused("TABLESAMPLE is not used: the relations of a query are views, which cannot be sampled; take a part of the rows with WHERE random() < 0.1, or with ORDER BY random() LIMIT n")
	case "operator":
		if isP(w.at(i+1), "(") {
			return i + 1, true, refused("the form OPERATOR(...) is not used; write the operator itself (a + b, a || b)")
		}
	}
	return i + 1, false, nil
}

// asWord reads the AS of CAST(x AS type), after which a type stands, and the AS before a list of columns with their types (f(x) AS (a int)).
func (w *walker) asWord(i int) (int, *Error) {
	if f := w.top(); f.cast && !f.castSet {
		f.castSet = true
		return w.typeAt(i + 1)
	}
	if isP(w.at(i+1), "(") && isP(w.at(i-1), ")") && !subqueryStarts(w.toks, i+2) {
		if c := closeOf(w.toks, i+1); c > 0 {
			return i + 1, w.columnTypes(i+1, c)
		}
	}
	return i + 1, nil
}

// call judges a name that is followed by an opening parenthesis (at end). A call of a function is one of the lists; a word of the language, the name of a list of
// columns that the query gives to a table or to a CTE, are not calls.
func (w *walker) call(parts []token, end int) *Error {
	switch len(parts) {
	case 1:
		return w.plainCall(parts[0], end)
	case 2:
		return w.qualifiedCall(parts[0], parts[1], end)
	}
	return refused("the function " + dotted(parts) + " is named with more than a schema before it, and a query does not call it")
}

func (w *walker) unknownFunction(t token) *Error {
	return refused("the function " + t.text + " is not one that a query may call; the functions it may call are listed in " + docPointer)
}

func (w *walker) plainCall(t token, end int) *Error {
	if t.kind == tWord && keywords[t.text] {
		return nil
	}
	listed := allowedFunctions[t.text] || allowedTypes[t.text] || pgschema.IsGraphFunction(t.text)
	if why := systemName(t); why != "" && !listed {
		return refused(why)
	}
	// a name that gives a name to a CTE or to a table with its columns is no call, whatever else the name is: the types of its columns are judged
	if ok, err := w.definition(end-1, end); err != nil || ok {
		return err
	}
	return w.listedCall(t, end)
}

// listedCall lets a call through that the lists name: the functions, the types written as a call, the method of a sample, the graph functions.
func (w *walker) listedCall(t token, end int) *Error {
	name := t.text
	switch {
	case name == "current_setting":
		return w.settingCall(end)
	case allowedFunctions[name]:
		w.open = frame{fn: true, cast: name == "cast" && t.kind == tWord}
		return w.configArgument(name, end)
	case allowedTypes[name]:
		w.open = frame{fn: true} // date(x), text(x): the call of a type is the cast to it, and the types are the list
		return nil
	case pgschema.IsGraphFunction(name):
		return nil
	}
	return w.unknownFunction(t)
}

// settingCall lets current_setting through for the settings of the run, and says why it is refused for any other.
func (w *walker) settingCall(end int) *Error {
	if !ownSetting(w.toks, end-1) {
		return refused("the function current_setting reads only the settings of the run of the query itself, written by name ('work_mem', 'statement_timeout', ...); any other setting tells about the server")
	}
	w.open = frame{fn: true}
	return nil
}

// qualifiedCall judges schema.function(...): the system schema holds the functions of the list, and a query schema its own functions (the graph functions).
func (w *walker) qualifiedCall(q, f token, end int) *Error {
	switch {
	case q.text == "pg_catalog" && f.text == "current_setting":
		return w.settingCall(end)
	case q.text == "pg_catalog" && allowedFunctions[f.text]:
		w.open = frame{fn: true}
		return w.configArgument(f.text, end)
	case q.text == "pg_catalog" && allowedTypes[f.text]:
		w.open = frame{fn: true}
		return nil
	case setSchemaForm.MatchString(q.text) && pgschema.IsGraphFunction(f.text):
		w.s.schemas = append(w.s.schemas, q.text)
		return nil
	case q.text == "pg_catalog" || setSchemaForm.MatchString(q.text):
		return w.unknownFunction(f)
	}
	return refused("the function " + q.text + "." + f.text + " is in a schema that a query does not call functions of; a query calls the functions of its own schema and of the list in " + docPointer)
}

// definition says whether a name followed by a parenthesis (at open) gives a name to something that the query defines: a CTE with a list of columns, or the alias of a
// table with its columns (AS t(a, b), or after the closing parenthesis of a table that is a call or a query). The columns of an alias may carry types, which are judged.
func (w *walker) definition(i, open int) (bool, *Error) {
	c := closeOf(w.toks, open)
	if c < 0 {
		return false, nil
	}
	prev := w.at(i - 1)
	switch {
	case w.cteHead(prev, c):
		return true, nil
	case isP(prev, ")") || isBare(prev, "as"):
		return true, w.columnTypes(open, c)
	}
	return false, nil
}

// cteHead says whether name(columns) is the head of a CTE: it follows WITH or RECURSIVE, or it stands in the list of CTEs and not in a list of tables, and AS ( comes
// after the columns.
func (w *walker) cteHead(prev token, c int) bool {
	n := w.at(c + 2)
	opens := isBare(w.at(c+1), "as") && (isP(n, "(") || isBare(n, "materialized") || (isBare(n, "not") && isBare(w.at(c+3), "materialized")))
	return opens && (isBare(prev, "with") || isBare(prev, "recursive") || (isP(prev, ",") && !w.inRel && !w.top().from))
}

// columnTypes judges the types in a list of columns that has them (AS t(a int, b text)): the word after the name of a column is a type.
func (w *walker) columnTypes(open, c int) *Error {
	depth, start := 0, open+1
	for j := open + 1; j <= c; j++ {
		t := w.toks[j]
		if depth == 0 && (j == c || isP(t, ",")) {
			if err := w.columnItem(start, j); err != nil {
				return err
			}
			start = j + 1
		}
		switch {
		case isP(t, "("):
			depth++
		case isP(t, ")"):
			depth--
		}
	}
	return nil
}

func (w *walker) columnItem(start, end int) *Error {
	if end-start < 2 || !isName(w.toks[start]) || !isName(w.toks[start+1]) {
		return nil
	}
	w.typed[start+1] = true
	_, err := w.typeAt(start + 1)
	return err
}

// typeAt judges the type that is written at i (after :: or after the AS of a CAST) and gives the index after its name.
func (w *walker) typeAt(i int) (int, *Error) {
	if !isName(w.at(i)) {
		return i, nil
	}
	parts, end := chainAt(w.toks, i)
	return end, w.typeName(parts)
}

// typedConstant judges a name that stands before a text constant: a type (date '2024-01-01'), or a word of the language (LIKE 'a%', THEN 'x').
func (w *walker) typedConstant(parts []token) *Error {
	if len(parts) == 1 && parts[0].kind == tWord && keywords[parts[0].text] {
		return nil
	}
	return w.typeName(parts)
}

// typeName judges the name of a type: one of the list, with no schema before it or with pg_catalog.
func (w *walker) typeName(parts []token) *Error {
	last := parts[len(parts)-1]
	if len(parts) > 2 || (len(parts) == 2 && parts[0].text != "pg_catalog") {
		return refused("the type " + dotted(parts) + " is named with a schema, and a query uses only the types in " + docPointer)
	}
	if !allowedTypes[last.text] {
		return refused("the type " + last.text + " is not one that a query may use; the types it may use are listed in " + docPointer)
	}
	return nil
}

// reference judges a name that is none of the above: a column, a table, an alias, a schema before a table. The words that stand for a value of the server are refused, and
// so is a table that a schema other than the query schema is written before; the schema of the query is kept for CheckSchemas.
func (w *walker) reference(parts []token, rel bool) *Error {
	for _, p := range parts {
		if why := systemName(p); why != "" {
			return refused(why)
		}
	}
	if first := parts[0]; first.kind == tWord && valueKeywords[first.text] {
		return refused("the word " + first.text + " tells about the server and is not allowed")
	}
	if len(parts) > 1 {
		return w.schemaBefore(parts[0].text, rel)
	}
	return nil
}

// schemaBefore looks at a name that stands before a dot: a storage schema is refused, a query schema is kept for CheckSchemas, and where a table is named any other
// schema is refused (a query reads the tables of its own schema).
func (w *walker) schemaBefore(name string, rel bool) *Error {
	switch {
	case storageSchemaForm.MatchString(name):
		return refused("the storage schema " + name + " is not readable")
	case setSchemaForm.MatchString(name):
		w.s.schemas = append(w.s.schemas, name)
	case rel:
		return refused("the table is named with the schema " + name + ", and a query reads the tables of its own schema: write the name of the table alone")
	}
	return nil
}

// configArgument judges the first argument of a function that may take a text search configuration. Whether it does is a matter of the number of arguments, not of what the
// first one looks like: to_tsvector, to_tsquery and the other functions of the list take a configuration first when they have two arguments, ts_headline when it has
// three or more (its two-argument form is a document and a query). A text constant in that place is one of the configurations of the system, and a parameter or a parenthesis (whose
// value would be taken for a name) is not allowed there; a value that is written with a cast (the cast is judged on its own) is a text and not a name.
func (w *walker) configArgument(name string, end int) *Error {
	if !configFunctions[name] {
		return nil
	}
	c := closeOf(w.toks, end)
	if c < 0 {
		return nil
	}
	args := commaCount(w.toks, end, c) + 1
	if args < 2 || (name == "ts_headline" && args < 3) {
		return nil
	}
	first := w.at(end + 1)
	switch {
	case first.kind == tString && isP(w.at(end+2), ",") && searchConfigs[unquoteConfig(first.text)]:
		return nil
	case (first.kind == tString || first.kind == tParam) && isP(w.at(end+2), ":") && isP(w.at(end+3), ":"):
		return nil
	case first.kind == tString || first.kind == tParam || isP(first, "("):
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
	var body string
	switch {
	case len(lit) >= 2 && lit[0] == '\'' && lit[len(lit)-1] == '\'':
		body = lit[1 : len(lit)-1]
	case len(lit) >= 3 && (lit[0] == 'e' || lit[0] == 'E') && lit[1] == '\'' && lit[len(lit)-1] == '\'':
		body = lit[2 : len(lit)-1]
	case len(lit) >= 2 && lit[0] == '$':
		end := strings.IndexByte(lit[1:], '$')
		if end < 0 {
			return ""
		}
		tag := lit[:end+2]
		if len(lit) < 2*len(tag) || !strings.HasSuffix(lit, tag) {
			return ""
		}
		body = lit[len(tag) : len(lit)-len(tag)]
	default:
		return ""
	}
	name := strings.TrimPrefix(body, "pg_catalog.")
	if strings.ContainsAny(name, "'\\\"$") {
		return ""
	}
	return name
}
