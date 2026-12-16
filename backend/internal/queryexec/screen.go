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
// refusals and is not complete; the layers below it do not rely on it, and it gives a person who made a plain mistake a clear answer. What the system of the
// database says of itself is the exception: the names of the catalogs and of the functions that tell about the server are an allow list, not a list of refusals (below,
// ADR-0252), because the database lets every role read most of them and a list of refusals would leave the next one that a version adds.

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

// systemPrefix is the start of the names the database keeps for itself: its catalogs, views, functions and types. Such a name is refused wherever it is written unless it is a
// function of allowedSystemFunctions, so that what lies behind them (the names of the other databases, the roles, the settings, the port) is not read by a query whatever
// account the server logs in as. A query of a person reads the schemas of its KG and needs nothing of the system but the functions of the list.
const systemPrefix = "pg_"

// allowedSystemFunctions are the functions of the system that tell nothing of the server and that a query may use: the type of a value, the size of a value, the test of a text.
var allowedSystemFunctions = map[string]bool{"pg_typeof": true, "pg_size_pretty": true, "pg_column_size": true, "pg_input_is_valid": true, "pg_input_error_info": true}

// serverFunctions are the functions, and serverFunctionPrefixes the families, that tell something of the server or of the database without a name of the system in them: its
// version, its settings, its address and port, the names of the database and the schemas, the rights of a role, the comments of the catalogs. They are refused when a call is
// written.
var serverFunctions = map[string]bool{
	"version": true, "current_setting": true, "current_database": true, "current_schema": true, "current_schemas": true, "row_security_active": true,
	"obj_description": true, "col_description": true, "shobj_description": true,
}

var serverFunctionPrefixes = []string{"has_", "to_reg", "inet_server_", "inet_client_"}

// serverWords are the bare words and types that tell the name of the account, of the database, or the oid of a name of the system.
var serverWords = map[string]bool{
	"current_user": true, "session_user": true, "current_role": true, "user": true, "current_catalog": true,
	"regclass": true, "regproc": true, "regprocedure": true, "regoper": true, "regoperator": true, "regtype": true, "regrole": true, "regnamespace": true,
	"regconfig": true, "regdictionary": true, "regcollation": true,
}

var (
	setSchemaForm     = regexp.MustCompile(`^q_[0-9]+_(open|restricted|confidential)(_r)?(_w)?$`)
	storageSchemaForm = regexp.MustCompile(`^s_[0-9]+$`)
)

// systemName says why a name is refused as one of the system of the database, or an empty text when it is not one: a name that starts with pg_ and is not an allowed function,
// the schema information_schema, a function that tells about the server (when it is called), a word that tells the account or the database.
func systemName(t token, isCall bool) string {
	name := t.text
	switch {
	case strings.HasPrefix(name, systemPrefix) && !(isCall && allowedSystemFunctions[name]):
		return "the name " + name + " belongs to the system of the database, which a query does not read"
	case name == "information_schema":
		return "the schema information_schema is not readable"
	case isCall && (serverFunctions[name] || hasAnyPrefix(name, serverFunctionPrefixes)):
		return "the function " + name + " tells about the server and is not allowed"
	case t.kind == tWord && serverWords[name]:
		return "the word " + strings.ToUpper(name) + " tells about the server and is not allowed"
	}
	return ""
}

// ownSettings are the settings of the run of the query itself, which a query may read by name: the ones the plan of a query sets and the ones the transaction holds. Any
// other setting (the version, the folders, the address) tells about the server and is refused with current_setting.
var ownSettings = map[string]bool{
	"'work_mem'": true, "'max_parallel_workers_per_gather'": true, "'statement_timeout'": true, "'lock_timeout'": true,
	"'transaction_read_only'": true, "'transaction_isolation'": true,
}

// ownSetting says whether the token at i is current_setting called with the plain name of one of the settings of the run: current_setting ( 'work_mem' ).
func ownSetting(toks []token, i int) bool {
	t := toks[i]
	return t.kind == tWord && t.text == "current_setting" && i+3 < len(toks) && toks[i+1].text == "(" && toks[i+1].kind == tPunct &&
		toks[i+2].kind == tString && ownSettings[toks[i+2].text] && toks[i+3].kind == tPunct && toks[i+3].text == ")"
}

func hasAnyPrefix(name string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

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
	if len(sql) > maxBytes {
		return nil, refused("the text is longer than " + strconv.Itoa(maxBytes) + " bytes")
	}
	if !utf8.ValidString(sql) {
		return nil, refused("the text is not valid UTF-8")
	}
	toks, bad := lex(sql)
	if bad != "" {
		return nil, refused(bad)
	}
	toks, end := trimSemicolons(toks, len(sql))
	if len(toks) == 0 {
		return nil, refused("the query is empty")
	}
	if first := toks[0]; !(first.kind == tWord && startWords[first.text]) && !(first.kind == tPunct && first.text == "(") {
		return nil, refused("only a query that reads (SELECT, WITH, VALUES or TABLE) is run")
	}
	out := &Screened{Text: sql[:end]}
	if err := out.scan(toks, nargs); err != nil {
		return nil, err
	}
	return out, nil
}

func refused(why string) *Error {
	return &Error{Reason: ReasonRejected, Message: "the query is refused: " + why}
}

// trimSemicolons takes the closing semicolons off the tokens and says where the text ends without them.
func trimSemicolons(toks []token, end int) ([]token, int) {
	for len(toks) > 0 && toks[len(toks)-1].kind == tPunct && toks[len(toks)-1].text == ";" {
		end = toks[len(toks)-1].start
		toks = toks[:len(toks)-1]
	}
	return toks, end
}

// scan goes over the tokens once: the parentheses must close, a placeholder must have its argument, and a name must be one the screen allows.
func (s *Screened) scan(toks []token, nargs int) *Error {
	depth := 0
	for i, t := range toks {
		var err *Error
		switch t.kind {
		case tPunct:
			depth, err = checkPunct(t, depth)
		case tParam:
			err = checkParam(t, nargs)
		case tWord, tQuoted:
			if ownSetting(toks, i) {
				continue
			}
			next := token{}
			if i+1 < len(toks) {
				next = toks[i+1]
			}
			err = s.checkName(t, next)
		}
		if err != nil {
			return err
		}
	}
	if depth != 0 {
		return refused("a parenthesis is not closed")
	}
	return nil
}

func checkPunct(t token, depth int) (int, *Error) {
	switch t.text {
	case ";":
		return depth, refused("more than one statement")
	case "(":
		return depth + 1, nil
	case ")":
		if depth == 0 {
			return depth, refused("a closing parenthesis has no opening one")
		}
		return depth - 1, nil
	}
	return depth, nil
}

func checkParam(t token, nargs int) *Error {
	if k, _ := strconv.Atoi(t.text); k < 1 || k > nargs {
		return refused("the placeholder $" + t.text + " has no argument")
	}
	return nil
}

// checkName refuses a word or a quoted name that is on the lists, and notes the query schema that a name before a dot is.
func (s *Screened) checkName(t token, next token) *Error {
	name := t.text
	if t.kind == tWord && forbiddenWords[name] {
		return refused("the word " + strings.ToUpper(name) + " is not allowed")
	}
	isCall := next.kind == tPunct && next.text == "("
	if why := systemName(t, isCall); why != "" {
		return refused(why)
	}
	if (isCall && forbiddenFunction(name)) || forbiddenRelations[name] {
		return refused("the function or view " + name + " is not allowed")
	}
	if strings.HasPrefix(name, "pg_temp") {
		return refused("the temporary schema is not allowed")
	}
	if next.kind == tPunct && next.text == "." {
		return s.checkQualifier(name)
	}
	return nil
}

// checkQualifier looks at a name that stands before a dot: a storage schema is refused, and a query schema is kept for CheckSchemas.
func (s *Screened) checkQualifier(name string) *Error {
	if storageSchemaForm.MatchString(name) {
		return refused("the storage schema " + name + " is not readable")
	}
	if setSchemaForm.MatchString(name) {
		s.schemas = append(s.schemas, name)
	}
	return nil
}

// CheckSchemas passes the schemas that the query names only when each is of the current set of the grade of the caller: the schemas of
// the grade and of those below it, the usual set or the one for a large apply, whichever the head of the KG says is the current (REQ-666,
// REQ-627). Without it a query could name the other set, and read the KG as it was not meant to be seen. A name in the database that is
// not a schema of this KG is refused by its rights.
func (s *Screened) CheckSchemas(kgNo int64, grade model.Sensitivity, watermark, scoped bool) *Error {
	allowed := map[string]bool{}
	for _, g := range pgschema.QueryGrades() {
		if gradeRank(g) <= gradeRank(grade) {
			name := pgschema.QuerySchemaName(kgNo, g, watermark)
			if scoped {
				// a caller whose rows are cut reads the scoped set and no schema of the usual one (ADR-0204)
				name = pgschema.ScopedSchemaName(kgNo, g, watermark)
			}
			allowed[name] = true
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
