package queryexec

import (
	"regexp"
	"strconv"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The screen is the second defence of the executor (REQ-666, REQ-581). The first is the database: a read-only transaction, the role of the
// grade, and the functions whose rights were taken back. The screen reads the text of a query the way the server does (strings, quoted
// names, comments that nest, dollar quotes) and refuses what no honest query needs: a second statement, a word that starts or changes
// something, a function or a type that a read of a KG does not need, a schema that is not the current set of the caller's grade. What a
// query may call and cast to is an allow list (screen_allow.go, ADR-0252), and every name is read in one form (quoted or not, in the case the
// server reads it) before any list is asked. The layers below the screen do not rely on it, and it gives a person who made a plain mistake a
// clear answer.

// startWords are the words a query may start with.
var startWords = map[string]bool{"select": true, "with": true, "values": true, "table": true}

// forbiddenWords are the bare words that no query that only reads needs. They start or change something, or they are what the wrapper
// of the executor and the database refuse anyway; the list keeps a person from learning that only from an error of the server. A word
// that is also a plain name in the data (load, lock, comment, start) is not here: the wrapper and the read-only transaction refuse the
// statements that use it. RETURNING is here because it is the one place beside a cast where a type is written without a name before it
// (JSON_OBJECT(... RETURNING type)).
var forbiddenWords = map[string]bool{
	"set": true, "reset": true, "do": true, "create": true, "alter": true, "drop": true, "grant": true, "revoke": true,
	"insert": true, "update": true, "delete": true, "truncate": true, "copy": true, "into": true, "call": true, "execute": true,
	"listen": true, "notify": true, "unlisten": true, "discard": true, "prepare": true, "declare": true, "vacuum": true, "explain": true,
	"returning": true,
}

var (
	setSchemaForm     = regexp.MustCompile(`^q_[0-9]+_(open|restricted|confidential)(_r)?(_w)?$`)
	storageSchemaForm = regexp.MustCompile(`^s_[0-9]+$`)
)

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
	w := &walker{s: s, toks: toks, nargs: nargs, frames: []frame{{}}, typed: map[int]bool{}}
	for i := 0; i < len(toks); {
		next, err := w.step(i)
		if err != nil {
			return err
		}
		i = next
	}
	if len(w.frames) != 1 {
		return refused("a parenthesis is not closed")
	}
	return nil
}

func checkParam(t token, nargs int) *Error {
	if k, _ := strconv.Atoi(t.text); k < 1 || k > nargs {
		return refused("the placeholder $" + t.text + " has no argument")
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
