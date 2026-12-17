package httpapi

import (
	"errors"
	"io"
	"net/http"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// bodyOf is the body of the request as the use case reads it: a read that fails because the body is over the limit
// of the server fails with the error the use case knows.
type bodyOf struct{ r io.Reader }

func (b bodyOf) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		err = &kgread.BodyTooLargeError{Limit: tooBig.Limit}
	}
	return n, err
}

func (c *call) body() io.Reader { return bodyOf{c.r.Body} }

// readBody decodes the JSON body into dst. An empty body is the empty object.
// It answers the problem itself and returns false when the body is not usable.
func (c *call) readBody(dst any) bool {
	if p := kgread.DecodeBody(c.body(), dst); p != nil {
		c.failProblem(p)
		return false
	}
	return true
}

// objectsSearch serves POST /v1/kgs/{kg}/objects:search: the objects that match the filters in the body, in pages.
func (c *call) objectsSearch() {
	ans, p := c.v().read.AskFind(c.r.Context(), c.request(), c.body())
	answerRead(c, "find", ans, p)
}

// batchGet serves POST /v1/kgs/{kg}/objects:batch-get: many objects in one call, each read as GET /v1/kgs/{kg}/objects/{object_id} reads it, counted in the per-hour read limit by the
// objects it returned (ADR-0223).
func (c *call) batchGet() {
	ans, p := c.v().read.AskBatchGet(c.r.Context(), c.request(), c.body())
	answerRead(c, "batch-get", ans, p)
}

// askReach serves POST /v1/kgs/{kg}/queries:reach: the objects that can be reached from an object along links of the named types.
func (c *call) askReach() {
	ans, p := c.v().read.AskReach(c.r.Context(), c.request(), c.body())
	answerRead(c, "reach", ans, p)
}

// readBudget refuses the read of an account that has read as many objects in the hour as it may: the same count as the MCP interface keeps (REQ-519,
// ADR-0213), answered 429 with the seconds to wait, as /mcp answers it. A route that gives data of the KG asks it before it reads.
func (c *call) readBudget() bool {
	if p := c.s.readLimits.Budget(c.subject.ID); p != nil {
		c.failProblem(p)
		return false
	}
	return true
}

// budgeted is a handler that asks readBudget first.
func budgeted(h func(*call)) func(*call) {
	return func(c *call) {
		if c.readBudget() {
			h(c)
		}
	}
}

// answerRead writes the result of a read of the KG, and keeps it in the read record (ADR-0201): the one place where an answer of a read leaves, so that
// every read that gives data of the KG is in the record, whichever route it came by. A read that was refused wrote nothing was read and leaves no line.
// A read that answers a list gives its rows as data and the rest in meta (ADR-0253).
func answerRead[D any](c *call, route string, res kgread.Result[D], p *kgread.Problem) {
	answerReadAs(c, route, res, p, nil)
}

// answerReadAs is answerRead for a read whose rows are cut to the fields the caller selected: project turns the rows into what is written (nil keeps them).
func answerReadAs[D any](c *call, route string, res kgread.Result[D], p *kgread.Problem, project func(rows any) any) {
	if p != nil {
		c.failProblem(p)
		return
	}
	c.readRecord(route, res.Reads, res.Count)
	c.s.readLimits.Read(c.subject.ID, res.Count)
	data, meta := listOut(res.Data, res.Meta)
	if project != nil {
		data = project(data)
	}
	c.kgOK(data, meta)
}

// listOut gives the data and the meta of an answer in the one shape of a list when the read is one: the rows are data, and what rode beside them is in meta.
func listOut(data any, meta map[string]any) (any, map[string]any) {
	rows, rest, ok := kgread.ListShape(data)
	if !ok {
		return data, meta
	}
	if meta == nil {
		meta = map[string]any{}
	}
	for k, v := range rest {
		meta[k] = v
	}
	return rows, meta
}

// answer writes the result of a question read from a KG, or its problem.
func (c *call) answer(data any, meta map[string]any, p *kgread.Problem) {
	if p != nil {
		c.failProblem(p)
		return
	}
	c.kgOK(data, meta)
}

// schemaRead serves GET /v1/kgs/{kg}/schema: the description of the model in pieces (name= narrows the list or reads one name in full, full=true adds the
// descriptions), the same the MCP tool kg_schema gives.
func (c *call) schemaRead() {
	if !c.graphReady() {
		return
	}
	lq, fail := parseListQuery(c.r.URL.Query(), &listDef{}, "name", "full")
	if fail != nil {
		c.fail(fail.code, fail.params)
		return
	}
	in := kgread.SchemaInput{Name: lq.others["name"]}
	switch lq.others["full"] {
	case "", "false":
	case "true":
		in.Full = true
	default:
		c.fail("invalid_input.param_invalid", map[string]any{"param": "full", "expected": "true or false"})
		return
	}
	ans, p := c.v().read.DescribeModel(c.r.Context(), c.request(), in)
	c.answer(ans.Data, ans.Meta, p)
}
