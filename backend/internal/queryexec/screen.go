package queryexec

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The screen is the second defence of the executor (REQ-666, REQ-581). The first is the database: a read-only transaction, the role of the
// grade, and the functions whose rights were taken back. The screen reads the text of a query the way the server does (strings, quoted
// names, comments that nest, dollar quotes) and refuses what no honest query needs: a second statement, a word that starts or changes
// something, a function that the database also refuses, a schema that is not the current set of the caller's grade. It is a list of
// refusals and is not complete; the layers below it do not rely on it, and it gives a person who made a plain mistake a clear answer.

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

// lex cuts a text into tokens as the server would read it. A text it cannot cut (an end of file in a string, a comment or a quoted name;
// a NUL byte; a Unicode escape form, whose text the screen cannot read by eye) is an error.
func lex(sql string) ([]token, string) {
	var out []token
	n := len(sql)
	for i := 0; i < n; {
		c := sql[i]
		switch {
		case c == 0:
			return nil, "a NUL byte is not text"
		case isSpace(c):
			i++
		case c == '-' && i+1 < n && sql[i+1] == '-':
			for i < n && sql[i] != '\n' && sql[i] != '\r' {
				i++
			}
		case c == '/' && i+1 < n && sql[i+1] == '*':
			depth := 1
			i += 2
			for i < n && depth > 0 {
				switch {
				case sql[i] == '/' && i+1 < n && sql[i+1] == '*':
					depth++
					i += 2
				case sql[i] == '*' && i+1 < n && sql[i+1] == '/':
					depth--
					i += 2
				default:
					i++
				}
			}
			if depth > 0 {
				return nil, "a comment is not closed"
			}
		case c == '\'':
			end, ok := scanString(sql, i, false)
			if !ok {
				return nil, "a string is not closed"
			}
			out = append(out, token{tString, sql[i:end], i, end})
			i = end
		case c == '"':
			j := i + 1
			var name strings.Builder
			for {
				if j >= n {
					return nil, "a quoted name is not closed"
				}
				if sql[j] == '"' {
					if j+1 < n && sql[j+1] == '"' {
						name.WriteByte('"')
						j += 2
						continue
					}
					break
				}
				name.WriteByte(sql[j])
				j++
			}
			out = append(out, token{tQuoted, name.String(), i, j + 1})
			i = j + 1
		case c == '$':
			if i+1 < n && isDigit(sql[i+1]) {
				j := i + 1
				for j < n && isDigit(sql[j]) {
					j++
				}
				out = append(out, token{tParam, sql[i+1 : j], i, j})
				i = j
				continue
			}
			j := i + 1
			if j < n && (sql[j] == '_' || sql[j] >= 0x80 || (sql[j]|0x20 >= 'a' && sql[j]|0x20 <= 'z')) {
				for j < n && (sql[j] == '_' || sql[j] >= 0x80 || (sql[j]|0x20 >= 'a' && sql[j]|0x20 <= 'z') || isDigit(sql[j])) {
					j++
				}
			}
			if j < n && sql[j] == '$' {
				tag := sql[i : j+1]
				close := strings.Index(sql[j+1:], tag)
				if close < 0 {
					return nil, "a dollar-quoted string is not closed"
				}
				end := j + 1 + close + len(tag)
				out = append(out, token{tString, sql[i:end], i, end})
				i = end
				continue
			}
			out = append(out, token{tPunct, "$", i, i + 1})
			i++
		case isIdentStart(c):
			j := i
			for j < n && isIdentCont(sql[j]) {
				j++
			}
			word := strings.ToLower(sql[i:j])
			if j < n && sql[j] == '\'' && (word == "e" || word == "b" || word == "x" || word == "n") {
				end, ok := scanString(sql, j, word == "e")
				if !ok {
					return nil, "a string is not closed"
				}
				out = append(out, token{tString, sql[i:end], i, end})
				i = end
				continue
			}
			if word == "u" && j+1 < n && sql[j] == '&' && (sql[j+1] == '\'' || sql[j+1] == '"') {
				return nil, "a Unicode escape string or name is not accepted"
			}
			out = append(out, token{tWord, word, i, j})
			i = j
		case isDigit(c) || (c == '.' && i+1 < n && isDigit(sql[i+1])):
			j := i + 1
			for j < n && (isDigit(sql[j]) || isIdentCont(sql[j]) || sql[j] == '.') {
				j++
			}
			out = append(out, token{tNumber, sql[i:j], i, j})
			i = j
		default:
			out = append(out, token{tPunct, string(c), i, i + 1})
			i++
		}
	}
	return out, ""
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

// startWords are the words a query may start with.
var startWords = map[string]bool{"select": true, "with": true, "values": true, "table": true}

// forbiddenWords are the bare words that no query that only reads needs. They start or change something, or they are what the wrapper
// of the executor and the database refuse anyway; the list keeps a person from learning that only from an error of the server. A word
// that is also a plain name in the data (load, lock, comment, start) is not here: the wrapper and the read-only transaction refuse the
// statements that use it.
var forbiddenWords = map[string]bool{
	"set": true, "reset": true, "do": true, "create": true, "alter": true, "drop": true, "grant": true, "revoke": true,
	"insert": true, "update": true, "delete": true, "truncate": true, "copy": true, "into": true, "call": true, "execute": true,
	"listen": true, "notify": true, "unlisten": true, "discard": true, "prepare": true, "declare": true, "vacuum": true, "explain": true,
}

// forbiddenFunctions are the names of the functions the database takes the right to run from every caller of the executor
// (query-execution.md 2.2), and of those that run the text of a query they are given. A name is refused when a call is written (it is
// followed by an opening parenthesis); the relation and the views are refused by name wherever they are written.
var forbiddenFunctions = map[string]bool{
	"set_config": true, "pg_notify": true, "pg_logical_emit_message": true, "pg_export_snapshot": true, "pg_reload_conf": true,
	"pg_log_backend_memory_contexts": true, "pg_terminate_backend": true, "pg_cancel_backend": true, "pg_stat_file": true,
	"pg_rotate_logfile": true, "pg_switch_wal": true, "pg_create_restore_point": true, "pg_promote": true, "pg_drop_replication_slot": true,
	"ts_stat": true, "pg_sleep": true,
}

// forbiddenPrefixes are the families of such names.
var forbiddenPrefixes = []string{
	"lo_", "pg_advisory_", "pg_try_advisory_", "pg_sleep", "pg_read_", "pg_ls_", "pg_current_xact_id", "txid_current", "pg_replication_", "pg_backup_",
	"pg_wal_", "dblink", "query_to_xml", "cursor_to_xml", "table_to_xml", "schema_to_xml", "database_to_xml", "pg_stat_get_activity",
	"pg_copy_", "pg_create_", "pg_drop_",
}

// forbiddenRelations are the names that are refused wherever they are written.
var forbiddenRelations = map[string]bool{"pg_stat_activity": true, "pg_stat_ssl": true, "pg_stat_gssapi": true}

var (
	setSchemaForm     = regexp.MustCompile(`^q_[0-9]+_(open|restricted|confidential)(_w)?$`)
	storageSchemaForm = regexp.MustCompile(`^s_[0-9]+$`)
)

func forbiddenFunction(name string) bool {
	if forbiddenFunctions[name] {
		return true
	}
	for _, p := range forbiddenPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// Screened is a text that passed the first part of the screen: the text without its closing semicolons, and the schemas that it names.
type Screened struct {
	Text    string
	schemas []string // the names of the query schemas that stand before a dot
}

// Screen reads a query and says why it is refused, or gives the text to wrap. nargs is how many arguments the call has: a placeholder
// beyond them is refused, because the one after the last is the limit of the wrapper.
func Screen(sql string, nargs, maxBytes int) (*Screened, *Error) {
	refuse := func(why string) (*Screened, *Error) {
		return nil, &Error{Reason: ReasonRejected, Message: "the query is refused: " + why}
	}
	if len(sql) > maxBytes {
		return refuse("the text is longer than " + strconv.Itoa(maxBytes) + " bytes")
	}
	if !utf8.ValidString(sql) {
		return refuse("the text is not valid UTF-8")
	}
	toks, bad := lex(sql)
	if bad != "" {
		return refuse(bad)
	}
	end := len(sql)
	for len(toks) > 0 && toks[len(toks)-1].kind == tPunct && toks[len(toks)-1].text == ";" {
		end = toks[len(toks)-1].start
		toks = toks[:len(toks)-1]
	}
	if len(toks) == 0 {
		return refuse("the query is empty")
	}
	first := toks[0]
	if !(first.kind == tWord && startWords[first.text]) && !(first.kind == tPunct && first.text == "(") {
		return refuse("only a query that reads (SELECT, WITH, VALUES or TABLE) is run")
	}
	depth := 0
	out := &Screened{Text: sql[:end]}
	for i, t := range toks {
		next := token{}
		if i+1 < len(toks) {
			next = toks[i+1]
		}
		switch t.kind {
		case tPunct:
			switch t.text {
			case ";":
				return refuse("more than one statement")
			case "(":
				depth++
			case ")":
				depth--
				if depth < 0 {
					return refuse("a closing parenthesis has no opening one")
				}
			}
		case tParam:
			if k, _ := strconv.Atoi(t.text); k < 1 || k > nargs {
				return refuse("the placeholder $" + t.text + " has no argument")
			}
		case tWord, tQuoted:
			name := t.text
			if t.kind == tWord && forbiddenWords[name] {
				return refuse("the word " + strings.ToUpper(name) + " is not allowed")
			}
			isCall := next.kind == tPunct && next.text == "("
			if (isCall && forbiddenFunction(name)) || forbiddenRelations[name] {
				return refuse("the function or view " + name + " is not allowed")
			}
			if strings.HasPrefix(name, "pg_temp") {
				return refuse("the temporary schema is not allowed")
			}
			if next.kind == tPunct && next.text == "." {
				if storageSchemaForm.MatchString(name) {
					return refuse("the storage schema " + name + " is not readable")
				}
				if setSchemaForm.MatchString(name) {
					out.schemas = append(out.schemas, name)
				}
			}
		}
	}
	if depth != 0 {
		return refuse("a parenthesis is not closed")
	}
	return out, nil
}

// CheckSchemas passes the schemas that the query names only when each is of the current set of the grade of the caller: the schemas of
// the grade and of those below it, the usual set or the one for a large apply, whichever the head of the KG says is the current (REQ-666,
// REQ-627). Without it a query could name the other set, and read the KG as it was not meant to be seen. A name in the database that is
// not a schema of this KG is refused by its rights.
func (s *Screened) CheckSchemas(kgNo int64, grade model.Sensitivity, watermark bool) *Error {
	allowed := map[string]bool{}
	for _, g := range pgschema.QueryGrades() {
		if gradeRank(g) <= gradeRank(grade) {
			allowed[pgschema.QuerySchemaName(kgNo, g, watermark)] = true
		}
	}
	for _, name := range s.schemas {
		if !allowed[name] {
			return &Error{Reason: ReasonRejected, Message: "the query is refused: the schema " + name + " is not one this query may read"}
		}
	}
	return nil
}

func gradeRank(g model.Sensitivity) int {
	for i, x := range pgschema.QueryGrades() {
		if x == g {
			return i
		}
	}
	return -1
}

// Wrap is the text the executor sends: the query as the only thing in a SELECT with a limit, so that whatever it holds is one query of
// at most limit rows. The new lines keep a comment at the end of the query from taking the closing parenthesis.
func Wrap(text string, limitParam int) string {
	return "SELECT * FROM (\n" + text + "\n) q LIMIT $" + strconv.Itoa(limitParam)
}
