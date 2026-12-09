package ingest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The parsers of the fixed list this slice has (ingestion.md 3.4). The others of the list come later.
const (
	ParserCSV       = "csv"
	ParserJSONLines = "json_lines"
	ParserXLSX      = "xlsx"
)

// The deletion rules of a dataset (ingestion.md 3.1); the slice has the first and the last.
const (
	DeletionAbsentInFull = "absent_in_full"
	DeletionNone         = "none"
)

// Column is one column of a dataset. Paths say where the value is: the header names of a CSV file, or the dotted
// paths into a JSON line; the first that exists is used, so a renamed column can keep its old path as a fallback.
// With no path the name itself is the path.
type Column struct {
	Name     string   `json:"name"`
	Paths    []string `json:"paths,omitempty"`
	Optional bool     `json:"optional,omitempty"`
	// Value is a value the column has in every row, whatever the source gives: a constant that the answer does not hold (the
	// vendor of every record of a source). A column with a value has no paths. Only the http and postgres adapters read it.
	Value *string `json:"value,omitempty"`
	// Sensitivity is how sensitive the values of the column are: open (the default), restricted or confidential (ADR-0008, REQ-173).
	// It goes with the values through a refinement, and an attribute that reads the column cannot be less sensitive than it.
	Sensitivity string `json:"sensitivity,omitempty"`
	// Note is free text for the person who reads the definition (what `ingest inspect -emit-source` guessed the values
	// to be); nothing reads it.
	Note string `json:"note,omitempty"`
}

// Dataset is a table a source gives (ingestion.md 3.1). The slice has raw datasets that are received as a whole
// (snapshot) from a file.
type Dataset struct {
	// ID follows the grammar of an id (ADR-0075).
	ID          string   `json:"id"`
	Name        string   `json:"name,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	ReceiveMode string   `json:"receive_mode,omitempty"`
	Parser      string   `json:"parser,omitempty"`
	NaturalKey  []string `json:"natural_key"`
	Deletion    string   `json:"deletion,omitempty"`
	Columns     []Column `json:"columns"`
	// Expectations are what the receiving judges the records of a run of the dataset by (REQ-170); a violation warns or fails the run.
	Expectations []Expectation `json:"expectations,omitempty"`
	// Delimiter is the separator of the fields of a CSV file: a comma (default), a tab, a semicolon or a vertical
	// bar, written as the character or as comma, tab, semicolon or pipe. Only the csv parser has it.
	Delimiter string `json:"delimiter,omitempty"`
	// LineTemplate is the shape of one line of a text file read by the lines parser, with places {name}, {name:word} and {name:number}
	// for the values (REQ-228). Only the lines parser has it, and the paths of the columns are the names of its places.
	LineTemplate string `json:"line_template,omitempty"`
	// IgnoreUndeclaredColumns leaves out the columns of the file that no column of the dataset reads, instead of
	// reporting each as undeclared_column. A declared column that is gone is still reported.
	IgnoreUndeclaredColumns bool `json:"ignore_undeclared_columns,omitempty"`
	// IgnoreRowsWithoutKey passes over, without a problem, the rows whose natural key columns are all empty (the
	// total line under a table, say). A row with only some of them empty is still reported as unreadable. The rows
	// passed over are counted in the summary as skipped_no_key and are no part of the rows received.
	IgnoreRowsWithoutKey bool `json:"ignore_rows_without_key,omitempty"`
	// Sheet says which sheet of a workbook the dataset is and how its rows are laid out. Only the xlsx parser has it.
	Sheet *SheetOptions `json:"sheet,omitempty"`
	// Request, RecordsPath, Pagination and PostReads are the fields of a dataset of an HTTP source: the request, where
	// in the response the records are, how the pages go, and whether the dataset reads with POST (sources-and-adapters.md 2.2).
	Request     *Request    `json:"request,omitempty"`
	RecordsPath string      `json:"records_path,omitempty"`
	Pagination  *Pagination `json:"pagination,omitempty"`
	PostReads   bool        `json:"post_reads,omitempty"`
	// ResponseFormat is how the response is read: json (one JSON value, the default) or json_lines (JSON values one after the
	// other, a record each, as an export that is streamed gives them). It is a field of a dataset of an HTTP source.
	ResponseFormat string `json:"response_format,omitempty"`
	// MissingArray and MaxElements belong to a records_path that opens an array inside each record ([*]): what a record that
	// has no array (or null) is, and the most elements one record may have. They are fields of a dataset of an HTTP source and
	// of a file of JSON lines.
	MissingArray string `json:"missing_array,omitempty"`
	MaxElements  int    `json:"max_elements,omitempty"`
	// Collect false makes the dataset a helper: it is read only to give values to a dataset that has it as its Parent, and has no
	// columns, no key and no rows. Parent says which dataset gives the values the request asks with, and OnNotFound skip that a 404
	// for one value is passed over (ADR-0111). They are fields of a dataset of an HTTP source.
	Collect    *bool   `json:"collect,omitempty"`
	Parent     *Parent `json:"parent,omitempty"`
	OnNotFound string  `json:"on_not_found,omitempty"`
	// Table and SQL say what a dataset of a PostgreSQL source reads: a table or view, or one statement; and
	// KeyCollation is the collation the natural key is ordered by, when it is not the column's own (sources-and-adapters.md 2.3).
	Table        string `json:"table,omitempty"`
	SQL          string `json:"sql,omitempty"`
	KeyCollation string `json:"key_collation,omitempty"`
	// Incremental says how a dataset with receive_mode incremental is read after a cursor (REQ-124, ADR-0189). Only http and postgres have it.
	Incremental *Incremental `json:"incremental,omitempty"`
}

// Source is a place data comes from (ingestion.md 3.1) with the datasets it gives.
type Source struct {
	// Version is the version of the document; none is version 1 (ADR-0075).
	Version   *int   `json:"version,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Adapter   string `json:"adapter"`
	Collector string `json:"collector,omitempty"`
	// Connection is where an http or postgres source is reached; a file source has none.
	Connection *Connection `json:"connection,omitempty"`
	// Disabled stops the runs of the source (sources-and-adapters.md 2.1).
	Disabled bool `json:"disabled,omitempty"`
	// Rank orders the sources of a KG where they give the same value (ADR-0148 decision 1): 0 or more, the lower first, 0 when it
	// is left out. Sources of one rank are ordered by their ids (SourcePlaces).
	Rank int `json:"rank,omitempty"`
	// Schedule makes the server run the source by itself, every so often (ADR-0183, REQ-121).
	Schedule *Schedule `json:"schedule,omitempty"`
	// Push opens the way for something outside to push the records of the source in an ingestion envelope (REQ-224). It is shut when it is
	// left out.
	Push     *Push     `json:"push,omitempty"`
	Datasets []Dataset `json:"datasets"`
	// Limits are the safety limits of the readers of workbook files; an unset one is the default.
	Limits *Limits `json:"limits,omitempty"`
	// Webhooks are the receiving webhooks of the source (ADR-0107).
	Webhooks []Webhook `json:"webhooks,omitempty"`
	// Windows are the times of day (UTC) the source may be read; none is any time (REQ-112).
	Windows []Window `json:"windows,omitempty"`
}

// Schedule is how often the server runs a source by itself. Every is a duration of a minute or more and at most 31 days, as Go writes
// one ("15m", "6h", "24h"); the next run is due that long after the last run of the source started, whoever started it. Apply is how the
// run is applied: auto (the default) or after_review. A run that a schedule starts and a safeguard stops waits for a person to confirm
// it instead of ending as canceled (ADR-0183).
type Schedule struct {
	Every string `json:"every"`
	Apply string `json:"apply,omitempty"`
}

// The least and the most a schedule may ask for.
const (
	MinScheduleEvery = time.Minute
	MaxScheduleEvery = 31 * 24 * time.Hour
)

// EveryDuration is the interval of the schedule; it is only the one of a schedule that was checked.
func (sc Schedule) EveryDuration() time.Duration {
	d, _ := time.ParseDuration(sc.Every)
	return d
}

// check says what is wrong with the schedule of the source, as definition.wrong_kind of the field.
func (sc *Schedule) check(c *collector, source string) {
	if sc == nil {
		return
	}
	if d, err := time.ParseDuration(sc.Every); err != nil || d < MinScheduleEvery || d > MaxScheduleEvery {
		c.add(ecDefWrongKind, ptr("schedule", "every"), Params{"field": "schedule.every", "wanted": "a duration from 1m to 744h, such as 15m or 6h", "given": sc.Every, "line": 0},
			"source %s: schedule.every is a duration from 1m to 744h such as 15m or 6h, not %q", source, sc.Every)
	}
	if sc.Apply != "" && sc.Apply != "auto" && sc.Apply != "after_review" {
		c.add(ecDefWrongKind, ptr("schedule", "apply"), Params{"field": "schedule.apply", "wanted": "auto or after_review", "given": sc.Apply, "line": 0},
			"source %s: schedule.apply is auto or after_review, not %q", source, sc.Apply)
	}
}

// Push is the way pushed records come into a source. Enabled opens it; DedupeWindow is how long the id of an event that was received is
// remembered, so that the same event sent again within it is received once ("168h" is the default, 7 days). After it the keys and the hashes
// of the contents keep a record that is sent again from changing anything.
type Push struct {
	Enabled      bool   `json:"enabled"`
	DedupeWindow string `json:"dedupe_window,omitempty"`
}

// The default, the least and the most of the window in which the id of a pushed event is remembered.
const (
	DefaultDedupeWindow = 7 * 24 * time.Hour
	MinDedupeWindow     = time.Hour
	MaxDedupeWindow     = 90 * 24 * time.Hour
)

// Window is the time the id of a pushed event is remembered: the default when none is given.
func (p Push) Window() time.Duration {
	if d, err := time.ParseDuration(p.DedupeWindow); err == nil {
		return d
	}
	return DefaultDedupeWindow
}

// check says what is wrong with the push of the source, as definition.wrong_kind of the field.
func (p *Push) check(c *collector, source string) {
	if p == nil || p.DedupeWindow == "" {
		return
	}
	if d, err := time.ParseDuration(p.DedupeWindow); err != nil || d < MinDedupeWindow || d > MaxDedupeWindow {
		c.add(ecDefWrongKind, ptr("push", "dedupe_window"), Params{"field": "push.dedupe_window", "wanted": "a duration from 1h to 2160h, such as 168h", "given": p.DedupeWindow, "line": 0},
			"source %s: push.dedupe_window is a duration from 1h to 2160h such as 168h, not %q", source, p.DedupeWindow)
	}
}

// decodeStrict reads one JSON document and refuses a field it does not know: a misspelt field of a definition
// must not be ignored. The error it returns is a DefinitionErrors of one error: the first thing the decoder met.
func decodeStrict(r io.Reader, doc, what string, into any) error {
	c := newCollector(doc)
	data, err := io.ReadAll(r)
	if err != nil {
		c.add(ecDefUnreadable, "", Params{"what": what}, "cannot read the %s: %s", what, err)
		return c.err()
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		decodeProblem(c, data, what, into, err)
		return c.err()
	}
	if dec.More() {
		c.add(ecDefManyDocuments, "", nil, "the %s has more than one JSON document", what)
		return c.err()
	}
	return nil
}

// decodeProblem records what the decoder refused, with the place of it in the document.
func decodeProblem(c *collector, data []byte, what string, into any, err error) {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		field := indexedPath(typeErr.Field)
		if typeErr.Field == "" {
			field = "the document"
		}
		line := lineOf(data, typeErr.Offset)
		c.add(ecDefWrongKind, pathPointer(typeErr.Field), Params{"field": field, "wanted": kindWanted(typeErr.Type), "given": kindGiven(typeErr.Value), "line": line},
			"the %s is not a valid definition: %s", what, wrongKindMessage(data, typeErr))
		return
	}
	name, unknown := strings.CutPrefix(err.Error(), "json: unknown field ")
	if !unknown {
		c.add(ecDefMalformed, "", Params{"detail": err.Error()}, "the %s is not a valid definition: %s", what, err)
		return
	}
	field := strings.Trim(name, `"`)
	path, allowed, found := locateUnknown(data, field, into)
	msg := err.Error()
	if found {
		msg += "; " + unknownFieldSentence(field, path, allowed)
	}
	where := ""
	if found {
		where = ptr(pathSteps(path)...)
	}
	params := Params{"field": field}
	if found {
		params["allowed"] = allowed
		where += ptr(field)
	}
	c.add(ecDefUnknownField, where, params, "the %s is not a valid definition: %s", what, msg)
}

// ParseSource reads and checks a source definition of the file flow: the adapter is file. A definition that is refused
// gives a *DefinitionErrors. A source of another adapter is refused here as one this build does not have, which is what
// the file flow of the command line is to say of it; ParseAdapterSource reads all three.
func ParseSource(r io.Reader) (Source, error) {
	return parseSourceFor(r, fileOnly, false)
}

// ParseAdapterSource reads and checks a source definition of any adapter: file, http or postgres (ADR-0090).
func ParseAdapterSource(r io.Reader) (Source, error) {
	return parseSourceFor(r, allAdapters, true)
}

var (
	fileOnly    = []string{AdapterFile}
	allAdapters = []string{AdapterFile, AdapterHTTP, AdapterPostgres}
)

// parseSourceFor reads a source of the adapters given. adapterFlow says that it is read for the flow of the adapters (see
// collector.adapterFlow), which is not told from the adapters, so that a change of the list changes nothing else.
func parseSourceFor(r io.Reader, adapters []string, adapterFlow bool) (Source, error) {
	var s Source
	if err := decodeStrict(r, DocumentSource, "source definition", &s); err != nil {
		return Source{}, err
	}
	return s.normalized(adapters, adapterFlow)
}

// normalized fills the defaults and checks the whole source.
func (s Source) normalized(adapters []string, adapterFlow bool) (Source, error) {
	c := newCollector(DocumentSource)
	s = s.normalize(c, adapters, adapterFlow)
	if err := c.err(); err != nil {
		return Source{}, err
	}
	return s, nil
}

func (s Source) normalize(c *collector, adapters []string, adapterFlow bool) Source {
	c.adapterFlow = adapterFlow
	c.checkVersion(s.Version, "source definition")
	if s.ID == "" {
		c.add(ecSrcIDMissing, ptr("id"), nil, "a source needs an id")
	}
	c.checkID(ecSrcIDInvalid, ptr("id"), "source", s.ID, nil)
	adapterOK := slices.Contains(adapters, s.Adapter)
	if !adapterOK {
		c.add(ecSrcAdapter, ptr("adapter"), Params{"source": s.ID, "adapter": s.Adapter, "supported": adapters},
			"source %s: adapter %q is not one this build has (only %s)", s.ID, s.Adapter, strings.Join(adapters, ", "))
	}
	if adapterOK {
		s = s.normalizeConnection(c)
	}
	if s.Collector == "" {
		s.Collector = "in_product"
	}
	// A dataset of a source whose adapter this build does not have is checked as it always was: by the rules of a file's
	// dataset, with nothing said of the fields of the other adapters.
	datasetAdapter := ""
	if adapterOK {
		datasetAdapter = s.Adapter
	}
	s.Limits.check(c, s.ID)
	checkWindows(c, s.ID, s.Windows)
	if s.Rank < 0 {
		c.add(ecSrcRank, ptr("rank"), Params{"source": s.ID, "value": s.Rank}, "source %s: rank is 0 or more (the lower first), not %d", s.ID, s.Rank)
	}
	s.Schedule.check(c, s.ID)
	s.Push.check(c, s.ID)
	if len(s.Datasets) == 0 {
		c.add(ecSrcNoDatasets, ptr("datasets"), Params{"source": s.ID}, "source %s has no dataset", s.ID)
	}
	first := map[string]int{}
	ds := make([]Dataset, len(s.Datasets))
	for i, d := range s.Datasets {
		nd := d.normalize(c, s.ID, datasetAdapter, i)
		if at, dup := first[nd.ID]; dup && nd.ID != "" {
			c.add(ecSrcDatasetDup, ptr("datasets", i, "id"), Params{"source": s.ID, "dataset": nd.ID, "first": at},
				"source %s: dataset %s appears twice", s.ID, nd.ID)
		} else if nd.ID != "" {
			first[nd.ID] = i
		}
		ds[i] = nd
	}
	s.Datasets = ds
	s.checkParents(c)
	s.checkSecretUse(c)
	s.Webhooks = s.normalizeWebhooks(c)
	return s
}

// normalized checks one dataset of the source and fills its defaults; the errors come as one error.
func (d Dataset) normalized(source string) (Dataset, error) {
	c := newCollector(DocumentSource)
	d = d.normalize(c, source, AdapterFile, 0)
	return d, c.err()
}

func (d Dataset) normalize(c *collector, source, adapter string, i int) Dataset {
	at := ptr("datasets", i)
	where := "source " + source + ", dataset " + d.ID
	if d.ID == "" {
		c.add(ecSrcDatasetID, at+ptr("id"), Params{"source": source}, "source %s: a dataset needs an id", source)
	}
	c.checkID(ecSrcDatasetBad, at+ptr("id"), "dataset", d.ID, Params{"source": source})
	if d.Kind == "" {
		d.Kind = "raw"
	}
	if d.ReceiveMode == "" {
		d.ReceiveMode = ReceiveSnapshot
	}
	helper := d.Helper()
	if helper {
		d.checkHelper(c, source, at)
	}
	d.Deletion = d.deletionOrDefault(helper)
	d.checkAdapterFields(c, source, adapter, at)
	parserOK := d.checkSupported(c, at, where, adapter)
	var cols []string
	if !helper {
		cols = d.checkColumns(c, at, where, source, adapter)
	}
	d = d.checkPlaces(c, source, adapter, at)
	d.checkIncremental(c, source, adapter, at)
	if parserOK {
		d.Sheet = d.Sheet.normalize(c, at+ptr("sheet"), d, where)
		d.Delimiter = normalizedDelimiterTo(c, at+ptr("delimiter"), d.Delimiter, d.Parser, d.ID, where)
		d.checkLineTemplate(c, at, where)
	}
	if len(d.Columns) > 0 && !helper {
		d.checkNaturalKey(c, at, cols, where)
		d.checkExpectations(c, source, at)
	}
	return d
}

// deletionOrDefault is the deletion rule of a dataset: a dataset that is only read for its values deletes nothing.
func (d Dataset) deletionOrDefault(helper bool) string {
	switch {
	case helper:
		return DeletionNone
	case d.Deletion == "":
		return DeletionAbsentInFull
	}
	return d.Deletion
}

// checkPlaces checks the records_path and the paths of the columns of the datasets that read JSON records.
func (d Dataset) checkPlaces(c *collector, source, adapter, at string) Dataset {
	if adapter == AdapterHTTP || adapter == AdapterPostgres {
		d = d.checkRecords(c, source, adapter, at)
		d.checkColumnPaths(c, source, at)
	}
	if d.readsRecordsPath(c, adapter) {
		d.checkRecordsPath(c, source, at)
		d.checkColumnPaths(c, source, at)
	}
	return d
}

// checkHelper says what a dataset that is only read for its values may not have: the fields that make rows.
func (d Dataset) checkHelper(c *collector, source, at string) {
	for _, f := range []namedSet{{"columns", len(d.Columns) > 0}, {"natural_key", len(d.NaturalKey) > 0}, {"deletion", d.Deletion != ""},
		{"ignore_rows_without_key", d.IgnoreRowsWithoutKey}} {
		if f.set {
			c.add(ecAdCollectHelperMapped, at+ptr(f.name), Params{"source": source, "dataset": d.ID, "field": f.name},
				"source %s, dataset %s: a dataset with collect false is read only for its values, and has no %s", source, d.ID, f.name)
		}
	}
}

// checkSupported refuses what this build does not have. It tells whether the parser is one of the build's.
func (d Dataset) checkSupported(c *collector, at, where, adapter string) bool {
	if d.Kind != "raw" || (d.ReceiveMode != ReceiveSnapshot && d.ReceiveMode != ReceiveIncremental) {
		c.add(ecSrcMode, at+ptr("kind"), Params{"dataset": d.ID, "kind": d.Kind, "receive_mode": d.ReceiveMode}, "%s: only raw datasets received as snapshot or incremental exist in this build", where)
	}
	parserOK := d.Parser == ParserCSV || d.Parser == ParserJSONLines || d.Parser == ParserXLSX || d.Parser == ParserLines
	if adapter == AdapterHTTP || adapter == AdapterPostgres {
		parserOK = false // the records of these adapters are JSON objects already, and there is no parser to check
	} else if !parserOK {
		c.add(ecSrcParser, at+ptr("parser"), Params{"dataset": d.ID, "parser": d.Parser, "supported": []string{ParserCSV, ParserJSONLines, ParserXLSX, ParserLines}},
			"%s: parser %q is not in this build (csv, json_lines, xlsx, lines)", where, d.Parser)
	}
	if d.Deletion != DeletionAbsentInFull && d.Deletion != DeletionNone {
		c.add(ecSrcDeletion, at+ptr("deletion"), Params{"dataset": d.ID, "deletion": d.Deletion, "supported": []string{DeletionAbsentInFull, DeletionNone}},
			"%s: deletion %q is not in this build", where, d.Deletion)
	}
	return parserOK
}

// checkColumns checks the names and returns the good ones. A column with no path is read by its own name.
func (d *Dataset) checkColumns(c *collector, at, where, source, adapter string) []string {
	if len(d.Columns) == 0 {
		c.add(ecSrcNoColumns, at+ptr("columns"), Params{"dataset": d.ID}, "%s has no column", where)
		return nil
	}
	var names []string
	for i := range d.Columns {
		col := &d.Columns[i]
		if col.Name == "" || slices.Contains(names, col.Name) {
			c.add(ecSrcColumnName, at+ptr("columns", i, "name"), Params{"dataset": d.ID, "name": col.Name},
				"%s: column name %q is empty or repeated", where, col.Name)
			continue
		}
		col.checkSensitivity(c, at+ptr("columns", i, "sensitivity"), where, d.ID)
		switch {
		case col.Value != nil && adapter != AdapterHTTP && adapter != AdapterPostgres:
			c.add(ecAdDsField, at+ptr("columns", i, "value"), Params{"source": source, "dataset": d.ID, "adapter": adapter, "field": "columns.value"},
				"%s: value of column %q is not a field of a column of a dataset of the %s adapter; a file has no record to give it to", where, clip(col.Name, idClipAt), adapter)
		case col.Value != nil && len(col.Paths) > 0:
			c.add(ecSrcColumnName, at+ptr("columns", i, "value"), Params{"dataset": d.ID, "name": col.Name},
				"%s: column %q has a value and paths; a column that has a constant value reads nothing from the records", where, clip(col.Name, idClipAt))
		case col.Value == nil && len(col.Paths) == 0:
			col.Paths = []string{col.Name}
		}
		names = append(names, col.Name)
	}
	return names
}

// checkNaturalKey checks that the natural key names columns of the dataset. The message lists the columns, so a key
// that was left to be filled in (as `ingest inspect -emit-source` leaves it) tells what to put there.
func (d Dataset) checkNaturalKey(c *collector, at string, cols []string, where string) {
	const what = "natural_key is the column, or the columns together, whose value tells one row from another"
	if len(d.NaturalKey) == 0 {
		c.add(ecSrcKeyEmpty, at+ptr("natural_key"), Params{"dataset": d.ID, "columns": cols},
			"%s: natural_key is empty, so the order of the rows would decide the result; %s. The columns are: %s", where, what, columnList(cols))
		return
	}
	for i, k := range d.NaturalKey {
		if !slices.Contains(cols, k) {
			c.add(ecSrcKeyColumn, at+ptr("natural_key", i), Params{"dataset": d.ID, "column": k, "columns": cols},
				"%s: natural_key names column %q that the dataset does not have; %s. The columns are: %s", where, k, what, columnList(cols))
		}
	}
}

// checkSensitivity tells a sensitivity that is none of the three.
func (col Column) checkSensitivity(c *collector, at, where, dataset string) {
	if col.Sensitivity == "" || model.Sensitivity(col.Sensitivity).Valid() {
		return
	}
	c.add(ecSrcColumnSensitivity, at, Params{"dataset": dataset, "name": col.Name, "sensitivity": clip(col.Sensitivity, idClipAt), "valid": sensitivityNames},
		"%s: sensitivity %q of column %q is none of open, restricted, confidential", where, clip(col.Sensitivity, idClipAt), clip(col.Name, idClipAt))
}
