package httpapi

import (
	"strconv"
)

// The rows of a query, in pages (ADR-0253 decision 5). A saved query that runs and a free-form query answer the same way: the rows are data, and meta has the
// columns, the point of the KG the rows were read at (as_of) and result_complete with the cursor of the next page. The executor gives rows from the first, so a
// page is cut from the rows it gave; the next page runs again at the point of the first (a change number it names), so that the pages are the rows of one state
// of the KG and not of the state at the time of each call.
const (
	// queryPageDefault and queryPageMax are the rows of a page when none is asked for, and the most a page may hold.
	queryPageDefault = 100
	queryPageMax     = 1000
	// queryRowCeiling is the most rows the server reads for one query over REST, in all its pages (the limit of the channel, queryexec.RESTMaxRows).
	queryRowCeiling = 10000
	// queryCursorGeneration marks the cursors of the rows of a query: they hold the offset, the change number and the generation of the first page.
	queryCursorGeneration = "query-rows"
)

// pageBody is the page a call asks for: how many rows, and where the previous page ended.
type pageBody struct {
	Limit  int    `json:"limit"`
	Cursor string `json:"cursor"`
}

// queryPage is the page being read: where it starts, how many rows it holds, and the point of the KG it is read at.
type queryPage struct {
	fp     string
	offset int
	limit  int
	pin    QueryPin
	// maxRows is how many rows to ask the executor for: the rows up to the end of the page and one more to know whether another page follows, cut at the
	// ceiling and at the max_rows the caller named.
	maxRows int
	// capped is the largest number of rows of the whole answer, from the ceiling and the max_rows of the caller.
	capped int
}

// startPage checks the page a call asks for and works out the point and the rows to read. false means the problem is answered. fp names the question (the
// same text gives the same fingerprint), so that a cursor is taken only with the question it came from.
func (c *call) startPage(pb pageBody, fp string, pin QueryPin, maxRows int) (queryPage, bool) {
	p := queryPage{fp: fp, limit: pb.Limit, pin: pin}
	if p.limit == 0 {
		p.limit = queryPageDefault
	}
	if p.limit < 0 || p.limit > queryPageMax {
		c.fail("invalid_input.limit_invalid", map[string]any{"min": 1, "max": queryPageMax})
		return p, false
	}
	p.capped = queryRowCeiling
	if maxRows > 0 {
		p.capped = min(maxRows, queryRowCeiling)
	}
	if pb.Cursor != "" {
		cur, status := decodeCursor(pb.Cursor, queryCursorGeneration, fp)
		offset, seq, gen, ok := rowsPlace(cur)
		if status != cursorOK || !ok {
			c.fail("invalid_input.cursor_invalid", nil)
			return p, false
		}
		p.offset = offset
		if p.pin.KGVersionID == "" { // a sealed version holds still by itself; the head is held at the change number of the first page
			p.pin.ChangeSeq, p.pin.Generation = seq, gen
		}
	}
	p.maxRows = min(p.offset+p.limit+1, p.capped)
	return p, true
}

// rowsPlace reads the place a cursor of the rows holds.
func rowsPlace(cur cursorBody) (offset int, seq, gen int64, ok bool) {
	if len(cur.Keys) != 3 {
		return 0, 0, 0, false
	}
	offset, err := strconv.Atoi(cur.Keys[0])
	if err != nil || offset < 0 {
		return 0, 0, 0, false
	}
	seq, err1 := strconv.ParseInt(cur.Keys[1], 10, 64)
	gen, err2 := strconv.ParseInt(cur.Keys[2], 10, 64)
	return offset, seq, gen, err1 == nil && err2 == nil
}

// cut gives the rows of the page out of the rows the executor gave, the cursor of the next page ("" on the last), and whether the answer was cut by a limit
// that is not the page: the rows ran out at the ceiling or at the max_rows of the caller, with more rows behind them.
func (p queryPage) cut(a QueryAnswer) (rows [][]any, next string, truncated bool) {
	all := a.Rows
	start := min(p.offset, len(all))
	end := min(p.offset+p.limit, len(all))
	rows = append([][]any{}, all[start:end]...)
	if len(all) > p.offset+p.limit {
		next = encodeCursor(cursorBody{Gen: queryCursorGeneration, Query: p.fp, ID: "rows",
			Keys: []string{strconv.Itoa(p.offset + p.limit), strconv.FormatInt(a.ChangeSeq, 10), strconv.FormatInt(a.Generation, 10)}})
		return rows, next, false
	}
	return rows, "", a.Truncated
}

// answerRows writes the rows of a query: the same answer for a saved query and a free-form one. kg is what the caller named; as_of tells the KG by its id and
// its alias.
func (c *call) answerRows(a QueryAnswer, kg string, p queryPage, rows [][]any, next string, truncated bool) {
	if kg == "" {
		kg = "main"
	}
	ref := c.kgRef(kg)
	c.s.readLimits.Read(c.subject.ID, len(rows))
	var sealed any
	if p.pin.KGVersionID != "" {
		sealed = p.pin.KGVersionID
	}
	volatile := "current"
	if a.Pinned {
		volatile = "omitted"
	}
	var cursor any
	if next != "" {
		cursor = next
	}
	// reason is the code (it is the same for every cut at the row limit) and the hint is the sentence that says what to do about it
	var reason any
	hint := textOrNil(a.Hint)
	if truncated {
		reason = "row_limit"
		if hint == nil {
			hint = "The answer stops at the most rows one query gives (the ceiling of the server, or the max_rows of the call); narrow the query, for example with a WHERE clause or a smaller column list."
		}
	}
	total, relation := p.offset+len(rows), "eq"
	if next != "" || truncated {
		total, relation = len(a.Rows), "gte"
	}
	meta := map[string]any{
		"as_of": map[string]any{"kg": ref.ID, "kg_alias": ref.AliasValue(), "generation": a.Generation, "change_seq": a.ChangeSeq, "sealed_version": sealed, "pinned": a.Pinned,
			"volatile_as_of": volatile},
		"result_complete": map[string]any{"total": total, "total_relation": relation, "returned": len(rows), "truncated": truncated, "reason": reason, "next_cursor": cursor,
			"has_more": next != ""},
		"columns": queryColumnViews(a.Columns), "elapsed_ms": a.ElapsedMS, "hint": hint,
	}
	c.ok(rows, meta)
}
