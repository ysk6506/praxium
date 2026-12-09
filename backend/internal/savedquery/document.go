package savedquery

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// Doc is the definition of a saved query as a person writes it (saved-queries.md 2). What the server works out is not in it: the columns, the
// lowest grade and the state are in the Record.
type Doc struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	SQL         string   `json:"sql"`
	Params      []Param  `json:"params"`
	Limits      Limits   `json:"limits"`
	Expose      []string `json:"expose"`
	Engine      string   `json:"engine"`
	// Plan is the settings of the plan the query asks for (REQ-624, ADR-0195); left out, the executor's own settings hold.
	Plan *PlanSettings `json:"plan,omitempty"`
}

// PlanSettings are the two settings of the plan a saved query may carry: the memory of one sort or hash, and the workers one node may start. They are the
// settings that change how a query is run and not what it gives, they are numbers inside the bounds of the executor, and nothing else about the plan
// (the use of an index, the order of a join) is set by a query: the plan is the database's, and a query that has drifted from it is warned of
// (CodePlanDrift) rather than forced.
type PlanSettings struct {
	WorkMemMB       int `json:"work_mem_mb,omitempty"`
	ParallelWorkers int `json:"parallel_workers,omitempty"`
}

// Param is a named value of the query. Default and Values are JSON values of the type of the param.
type Param struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Default     any    `json:"default,omitempty"`
	Required    bool   `json:"required"`
	Values      []any  `json:"values,omitempty"`
}

// Limits are the time and the rows a call of the query may take, inside the limits of the executor.
type Limits struct {
	TimeoutMS int `json:"timeout_ms"`
	MaxRows   int `json:"max_rows"`
}

// The types of a param.
const (
	TypeString    = "string"
	TypeInteger   = "integer"
	TypeNumber    = "number"
	TypeBoolean   = "boolean"
	TypeTimestamp = "timestamp"
)

// The places a query is offered (expose) and the one engine there is.
const (
	ExposeREST = "rest"
	ExposeMCP  = "mcp"
	EngineSQL  = "sql"
)

// ParamKG is the name every query takes without declaring it: the KG it runs on (saved-queries.md 2).
const ParamKG = "kg"

// DefaultKG is the KG a call runs on when it names none.
const DefaultKG = "main"

// The defaults of the limits: the limits of the channel of an agent, the narrower of the two.
const (
	DefaultTimeoutMS = 10000
	DefaultMaxRows   = queryexec.MCPMaxRows
)

var (
	idForm    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	paramForm = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	castTypes = map[string]string{TypeString: "text", TypeInteger: "bigint", TypeNumber: "numeric", TypeBoolean: "boolean", TypeTimestamp: "timestamptz"}
)

// ToolName is the name an MCP tool made of the query has: the id with - written _, and the prefix that keeps it from the tools of the product.
func ToolName(id string) string { return "q_" + strings.ReplaceAll(id, "-", "_") }

// Problem is one thing wrong with a definition: where it is (a pointer into the document), a stable code and the sentence. Grade is set for
// a problem of the preparation at one grade, Line and Column for one in the text of the SQL.
type Problem struct {
	Pointer  string `json:"pointer"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Severity string `json:"severity,omitempty"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	SQLState string `json:"sqlstate,omitempty"`
}

// The severities: an error breaks the query, a warning does not.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// The codes of the problems of a definition.
const (
	CodeRequired      = "saved_query.field.required"
	CodeFormat        = "saved_query.field.format"
	CodeValue         = "saved_query.field.value"
	CodeDuplicate     = "saved_query.field.duplicate"
	CodeParamUndecl   = "saved_query.param.undeclared"
	CodeParamUnused   = "saved_query.param.unused"
	CodeParamDefault  = "saved_query.param.default"
	CodeSQLRefused    = "saved_query.sql.refused"
	CodeSQLStar       = "saved_query.sql.select_star"
	CodeSQLPrepare    = "saved_query.sql.prepare_failed"
	CodeLimit         = "saved_query.limits.over_executor"
	CodeToolName      = "saved_query.id.tool_name_taken"
	CodeNoKG          = "saved_query.check.no_kg"
	CodeCheckBusy     = "saved_query.check.not_run"
	CodePlanDrift     = "saved_query.plan.drift"
	maxTitleBytes     = 200
	maxDescription    = 4000
	maxParams         = 32
	maxValues         = 100
	maxParamNameBytes = 63
)

func problem(pointer, code, format string, args ...any) Problem {
	return Problem{Pointer: pointer, Code: code, Message: fmt.Sprintf(format, args...), Severity: SeverityError}
}

// Normalize fills what a document leaves to its default: the engine, the limits and the places it is offered.
func (d Doc) Normalize() Doc {
	if d.Engine == "" {
		d.Engine = EngineSQL
	}
	if len(d.Expose) == 0 {
		d.Expose = []string{ExposeREST}
	}
	if d.Limits.TimeoutMS == 0 {
		d.Limits.TimeoutMS = DefaultTimeoutMS
	}
	if d.Limits.MaxRows == 0 {
		d.Limits.MaxRows = DefaultMaxRows
	}
	if d.Params == nil {
		d.Params = []Param{}
	}
	return d
}

// Validate is the part of the check that needs no database (saved-queries.md 3, items 4 and 5): the fields, the params, the limits, the text of
// the SQL, every one of the mistakes at once. It gives the text that the executor is sent, with the values as placeholders, in the order of
// Names.
func (d Doc) Validate() (*queryexec.Named, []Problem) {
	var ps []Problem
	ps = append(ps, d.fieldProblems()...)
	ps = append(ps, d.paramProblems()...)
	ps = append(ps, d.limitProblems()...)
	named, sqlProblems := d.sqlProblems()
	return named, append(ps, sqlProblems...)
}

func (d Doc) fieldProblems() []Problem {
	var ps []Problem
	switch {
	case d.ID == "":
		ps = append(ps, problem("/id", CodeRequired, "the id is required"))
	case !idForm.MatchString(d.ID):
		ps = append(ps, problem("/id", CodeFormat, "the id is a to z, 0 to 9, _ and -, starting with a letter, at most 64 characters"))
	}
	ps = append(ps, textProblem("/title", "the title is required", "the title", d.Title, maxTitleBytes)...)
	ps = append(ps, textProblem("/description", "the description is required: an agent reads it to know what the query is for", "the description", d.Description, maxDescription)...)
	if strings.TrimSpace(d.SQL) == "" {
		ps = append(ps, problem("/sql", CodeRequired, "the SQL is required"))
	}
	if d.Engine != "" && d.Engine != EngineSQL {
		ps = append(ps, problem("/engine", CodeValue, "the engine is sql"))
	}
	for i, e := range d.Expose {
		if e != ExposeREST && e != ExposeMCP {
			ps = append(ps, problem(fmt.Sprintf("/expose/%d", i), CodeValue, "a query is offered through rest or mcp"))
		}
	}
	return ps
}

// textProblem judges a text field that is required and has a longest size.
func textProblem(pointer, missing, name, text string, most int) []Problem {
	switch {
	case strings.TrimSpace(text) == "":
		return []Problem{problem(pointer, CodeRequired, "%s", missing)}
	case len(text) > most:
		return []Problem{problem(pointer, CodeValue, "%s is longer than %d bytes", name, most)}
	}
	return nil
}

func (d Doc) paramProblems() []Problem {
	var ps []Problem
	if len(d.Params) > maxParams {
		ps = append(ps, problem("/params", CodeValue, "a query has at most %d params", maxParams))
	}
	seen := map[string]bool{}
	for i, p := range d.Params {
		at := fmt.Sprintf("/params/%d", i)
		switch {
		case p.Name == "":
			ps = append(ps, problem(at+"/name", CodeRequired, "the name of a param is required"))
		case p.Name == ParamKG:
			ps = append(ps, problem(at+"/name", CodeValue, "kg is taken: every query takes it without declaring it"))
		case !paramForm.MatchString(p.Name) || len(p.Name) > maxParamNameBytes:
			ps = append(ps, problem(at+"/name", CodeFormat, "the name of a param is a to z, 0 to 9 and _, starting with a letter"))
		case seen[p.Name]:
			ps = append(ps, problem(at+"/name", CodeDuplicate, "the param %s is declared twice", p.Name))
		}
		seen[p.Name] = true
		ps = append(ps, p.typeProblems(at)...)
	}
	return ps
}

func (p Param) typeProblems(at string) []Problem {
	if _, ok := castTypes[p.Type]; !ok {
		return []Problem{problem(at+"/type", CodeValue, "the type of a param is string, integer, number, boolean or timestamp")}
	}
	var ps []Problem
	if p.Required && p.Default != nil {
		ps = append(ps, problem(at+"/default", CodeParamDefault, "a required param has no default: take one away"))
	}
	if p.Default != nil {
		if _, err := Coerce(p, p.Default); err != nil {
			ps = append(ps, problem(at+"/default", CodeParamDefault, "the default is not %s: %s", p.Type, err))
		}
	}
	if len(p.Values) > maxValues {
		ps = append(ps, problem(at+"/values", CodeValue, "a list of values has at most %d values", maxValues))
	}
	for j, v := range p.Values {
		if _, err := Coerce(p, v); err != nil {
			ps = append(ps, problem(fmt.Sprintf("%s/values/%d", at, j), CodeValue, "a value of the list is not %s: %s", p.Type, err))
		}
	}
	if p.Default != nil && len(p.Values) > 0 && !slices.ContainsFunc(p.Values, func(v any) bool { return sameValue(p, v, p.Default) }) {
		ps = append(ps, problem(at+"/default", CodeParamDefault, "the default is not one of the values"))
	}
	return ps
}

func (d Doc) limitProblems() []Problem {
	var ps []Problem
	mcp := slices.Contains(d.Expose, ExposeMCP)
	timeout, rows := queryexec.RESTTimeout, queryexec.RESTMaxRows
	if mcp {
		timeout, rows = queryexec.MCPTimeout, queryexec.MCPMaxRows
	}
	l := d.Limits
	if l.TimeoutMS < 0 || time.Duration(l.TimeoutMS)*time.Millisecond > timeout {
		ps = append(ps, problem("/limits/timeout_ms", CodeLimit, "the time limit is at most %d ms for a query offered through %s", timeout.Milliseconds(), channelWord(mcp)))
	}
	if l.MaxRows < 0 || l.MaxRows > rows {
		ps = append(ps, problem("/limits/max_rows", CodeLimit, "the row limit is at most %d for a query offered through %s", rows, channelWord(mcp)))
	}
	if p := d.Plan; p != nil {
		if p.WorkMemMB < 0 || p.WorkMemMB > queryexec.MaxWorkMemMB {
			ps = append(ps, problem("/plan/work_mem_mb", CodeLimit, "the memory of a sort or a hash is at most %d MB (0 keeps the executor's %d)", queryexec.MaxWorkMemMB, queryexec.DefaultWorkMemMB))
		}
		if p.ParallelWorkers < 0 || p.ParallelWorkers > queryexec.MaxParallelWorkers {
			ps = append(ps, problem("/plan/parallel_workers", CodeLimit, "a node of the plan starts at most %d workers (0 keeps none)", queryexec.MaxParallelWorkers))
		}
	}
	return ps
}

func channelWord(mcp bool) string {
	if mcp {
		return "mcp"
	}
	return "rest only"
}

// sqlProblems reads the text: the values must be :names that are declared, every declared name must be used, the text is no SELECT *, and
// the screen of the executor takes it.
func (d Doc) sqlProblems() (*queryexec.Named, []Problem) {
	if strings.TrimSpace(d.SQL) == "" {
		return nil, nil
	}
	types := map[string]string{}
	for _, p := range d.Params {
		types[p.Name] = castTypes[p.Type]
	}
	named, found := queryexec.ParseNamed(d.SQL, func(n string) string { return types[n] })
	var ps []Problem
	for _, f := range found {
		ps = append(ps, d.at(f, CodeSQLRefused))
	}
	for _, f := range queryexec.StarProblems(d.SQL) {
		ps = append(ps, d.at(f, CodeSQLStar))
	}
	if named == nil {
		return nil, ps
	}
	ps = append(ps, d.nameProblems(named, types)...)
	if len(ps) == 0 {
		if _, xe := queryexec.Screen(named.SQL, len(named.Names), queryexec.MaxSQLBytes); xe != nil {
			ps = append(ps, problem("/sql", CodeSQLRefused, "%s", strings.TrimPrefix(xe.Message, "the query is refused: ")))
		}
	}
	return named, ps
}

// nameProblems says the names of the text that no param declares and the params that the text does not use.
func (d Doc) nameProblems(named *queryexec.Named, types map[string]string) []Problem {
	var ps []Problem
	used := map[string]bool{}
	for _, n := range named.Names {
		used[n] = true
		if _, ok := types[n]; !ok {
			ps = append(ps, problem("/sql", CodeParamUndecl, "the text uses :%s, which is not declared in params", n))
		}
	}
	for i, p := range d.Params {
		if p.Name != "" && !used[p.Name] {
			ps = append(ps, problem(fmt.Sprintf("/params/%d/name", i), CodeParamUnused, "the param %s is not used in the SQL", p.Name))
		}
	}
	return ps
}

// at is a problem of the text at a place: the offset is said as a line and a column.
func (d Doc) at(f queryexec.NamedProblem, code string) Problem {
	p := problem("/sql", code, "%s", f.Message)
	p.Line, p.Column = 1, 1
	for i := 0; i < f.Offset && i < len(d.SQL); i++ {
		if d.SQL[i] == '\n' {
			p.Line++
			p.Column = 1
		} else {
			p.Column++
		}
	}
	return p
}

// Errors are the problems that break the query, the rest being warnings.
func Errors(ps []Problem) []Problem {
	var out []Problem
	for _, p := range ps {
		if p.Severity != SeverityWarning {
			out = append(out, p)
		}
	}
	return out
}
