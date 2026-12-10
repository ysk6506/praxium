package ingest

import "slices"

// The closed lists a definition chooses its values from (REQ-1270). A check of a document, the schema of the document in the contract
// and the catalogs a screen reads (GET /v1/catalog/{name}) all take their lists from here, so a value that a build accepts is a value the
// screen offers, and a list never has to be copied by hand.

// CatalogField is one field of an entry of a catalog (what an operation reads, say).
type CatalogField struct {
	Name     string
	Required bool
}

// CatalogEntry is one value of a closed list: its id (the text a definition holds), what it means, where it can be used (the adapters a parser
// belongs to, say) and the fields it reads.
type CatalogEntry struct {
	ID          string
	Description string
	AppliesTo   []string
	Fields      []CatalogField
}

func entries(list []string, describe map[string]string) []CatalogEntry {
	out := make([]CatalogEntry, 0, len(list))
	for _, id := range list {
		out = append(out, CatalogEntry{ID: id, Description: describe[id]})
	}
	return out
}

// ReceiveModes are the receive modes of a dataset: how a run reads it.
func ReceiveModes() []string { return []string{ReceiveSnapshot, ReceiveIncremental, ReceiveKafka} }

// DeletionRules are the deletion rules of a dataset.
func DeletionRules() []string { return []string{DeletionAbsentInFull, DeletionNone} }

// ParserIDs are the parsers of the files and responses a dataset is read with.
func ParserIDs() []string { return []string{ParserCSV, ParserJSONLines, ParserXLSX, ParserLines} }

// PureFunctions are the pure functions of the replace operation.
func PureFunctions() []string { return []string{FuncTrim, FuncLower, FuncUpper, FuncMap} }

// CastTypes are the value types the cast operation writes.
func CastTypes() []string { return slices.Clone(castTypes) }

// AuthKinds are the kinds of the authentication of an HTTP source.
func AuthKinds() []string { return slices.Clone(authKinds) }

// PaginationKinds are the kinds of the pagination of an HTTP dataset.
func PaginationKinds() []string { return slices.Clone(paginationKinds) }

// SensitivityLevels are the sensitivity levels of a column, from the least sensitive.
func SensitivityLevels() []string { return slices.Clone(sensitivityNames) }

// JoinKinds are the kinds of the join operation.
func JoinKinds() []string { return []string{JoinInner, JoinLeft} }

// KeepRules are the rules of the dedupe operation for which of the rows that are the same is kept.
func KeepRules() []string { return []string{KeepFirst, KeepLast} }

// ResponseFormats are the formats an HTTP response is read as.
func ResponseFormats() []string { return []string{ResponseJSON, ResponseJSONLines} }

// MissingArrayRules say what a record that has no array at the records_path is.
func MissingArrayRules() []string { return []string{MissingSeenOnly, MissingEmpty} }

// CursorKinds are the kinds of the cursor of an incremental dataset.
func CursorKinds() []string { return []string{CursorTime, CursorNumber} }

// CursorPlaces are the places an HTTP dataset carries its cursor in.
func CursorPlaces() []string { return []string{CursorInQuery, CursorInBody} }

// DelimiterNames are the names of the separators of a CSV file; the character itself is taken as well.
func DelimiterNames() []string {
	out := make([]string, 0, len(delimiterNames))
	for name := range delimiterNames {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// ExpectationKinds are the kinds of an expectation, in the order of the definition, with the fields each reads besides kind and on_violation.
func ExpectationKinds() []CatalogEntry {
	out := make([]CatalogEntry, 0, len(expectKinds))
	for _, k := range expectKinds {
		e := CatalogEntry{ID: k.kind}
		for _, f := range k.fields {
			e.Fields = append(e.Fields, CatalogField{Name: f, Required: f != "from" && f != "to"})
		}
		out = append(out, e)
	}
	return out
}

// opRequired are the fields each operation cannot do without (the check says which of them is missing); the others it reads are optional.
var opRequired = map[string][]string{
	OpFilter:        {"column"},
	OpFillEmpty:     {"column", "value"},
	OpReplace:       {"column", "function"},
	OpSplitColumn:   {"column", "separator", "into"},
	OpSelectRename:  {},
	OpCast:          {"column", "to"},
	OpRegexExtract:  {"column", "pattern", "into"},
	OpConcat:        {"columns", "into"},
	OpLookupReplace: {"column", "table"},
	OpExpandRows:    {"column", "separator", "into"},
	OpPivot:         {"group_by", "pivot_column", "value_column", "into"},
	OpJoin:          {"with", "on"},
	OpUnion:         {"inputs"},
	OpDedupe:        {"columns"},
}

// opReadsRowOps are the fields of the operations that the check of unused fields does not look at (they read one cell and say how to test or
// rewrite it).
var opReadsRowOps = map[string][]string{
	OpFilter:    {"column", "in", "not_in", "not_empty"},
	OpFillEmpty: {"column", "value"},
	OpReplace:   {"column", "function", "map"},
}

// OpCatalog are the operations of a refinement in the order of the guide: what each does and the fields it reads. An operation of the
// second group (Derived) makes a derived dataset and has to be the first of its refinement.
func OpCatalog() []CatalogEntry {
	about := map[string]string{
		OpFilter:        "Keeps the rows whose column passes a test: not_empty, in or not_in.",
		OpFillEmpty:     "Gives an empty cell of the column a value.",
		OpReplace:       "Rewrites the cells of the column with a function of the closed list (see pure-functions).",
		OpSplitColumn:   "Cuts a cell at a separator into new columns.",
		OpSelectRename:  "Keeps some columns and renames some.",
		OpCast:          "Writes a cell as the tidy text of a value type (see cast-types).",
		OpRegexExtract:  "Takes the groups of a regular expression (RE2) into new columns, one for each group.",
		OpConcat:        "Joins columns into one new column.",
		OpLookupReplace: "Looks a cell up in a table of the mapping and writes what it finds, in place or in a new column.",
		OpExpandRows:    "Makes a row of each part of a cell cut at a separator (a derived dataset).",
		OpPivot:         "Turns the rows of one column into columns, grouped by other columns (a derived dataset).",
		OpJoin:          "Joins the rows of this input with those of another dataset on pairs of columns (a derived dataset).",
		OpUnion:         "Puts the rows of other datasets after this one's (a derived dataset).",
		OpDedupe:        "Keeps one row of each group of rows that are the same on the columns (a derived dataset).",
	}
	out := make([]CatalogEntry, 0, len(SupportedOps))
	for _, id := range SupportedOps {
		reads := opReads[id]
		if reads == nil {
			reads = opReadsRowOps[id]
		}
		e := CatalogEntry{ID: id, Description: about[id]}
		if slices.Contains(derivedOps, id) {
			e.AppliesTo = []string{"derived"}
		} else {
			e.AppliesTo = []string{"row"}
		}
		for _, f := range reads {
			e.Fields = append(e.Fields, CatalogField{Name: f, Required: slices.Contains(opRequired[id], f)})
		}
		out = append(out, e)
	}
	return out
}

var derivedOps = []string{OpExpandRows, OpPivot, OpJoin, OpUnion, OpDedupe}

// OpFields are the fields an operation reads and the fields it cannot do without; the third is whether the operation is known.
func OpFields(op string) (reads, required []string, ok bool) {
	for _, e := range OpCatalog() {
		if e.ID != op {
			continue
		}
		for _, f := range e.Fields {
			reads = append(reads, f.Name)
			if f.Required {
				required = append(required, f.Name)
			}
		}
		return reads, required, true
	}
	return nil, nil, false
}

// ParserCatalog are the parsers, with the adapters that use them.
func ParserCatalog() []CatalogEntry {
	about := map[string]string{
		ParserCSV:       "A delimited text file with a header line (see delimiter).",
		ParserJSONLines: "A text file of one JSON value on each line.",
		ParserXLSX:      "A sheet of an Excel workbook (see sheet).",
		ParserLines:     "A text file of lines that fit a template (see line_template).",
	}
	out := entries(ParserIDs(), about)
	for i := range out {
		out[i].AppliesTo = []string{AdapterFile}
	}
	return out
}

// ReceiveModeCatalog are the receive modes with their meaning.
func ReceiveModeCatalog() []CatalogEntry {
	return entries(ReceiveModes(), map[string]string{
		ReceiveSnapshot:    "Every run reads the dataset whole.",
		ReceiveIncremental: "A run reads what changed after a cursor, and a whole read comes now and then (see incremental).",
		ReceiveKafka:       "The server reads the topic of a message broker all the time, and each message is one change of a record (adapter kafka, see topic).",
	})
}

// DeletionRuleCatalog are the deletion rules with their meaning.
func DeletionRuleCatalog() []CatalogEntry {
	return entries(DeletionRules(), map[string]string{
		DeletionAbsentInFull: "A record that a whole read does not give again is taken as deleted.",
		DeletionNone:         "A record that is not given again stays; nothing is deleted.",
	})
}

// PureFunctionCatalog are the pure functions of the replace operation with their meaning.
func PureFunctionCatalog() []CatalogEntry {
	return entries(PureFunctions(), map[string]string{
		FuncTrim:  "Takes the spaces off both ends of the cell.",
		FuncLower: "Writes the cell in lower case.",
		FuncUpper: "Writes the cell in upper case.",
		FuncMap:   "Looks the cell up in the map of the operation and keeps the cell when it is not there.",
	})
}

// CastTypeCatalog are the value types the cast operation writes.
func CastTypeCatalog() []CatalogEntry { return entries(CastTypes(), nil) }

// AuthKindCatalog are the kinds of authentication with their meaning.
func AuthKindCatalog() []CatalogEntry {
	out := entries(AuthKinds(), map[string]string{
		AuthNone:         "No credentials are sent.",
		AuthBearer:       "A bearer token from a secret goes in the Authorization header.",
		AuthBasic:        "A user name and a password from secrets go as basic authentication.",
		AuthHeader:       "A secret goes in a header the definition names.",
		AuthTokenRequest: "A token is asked of a token endpoint first and sent with the requests.",
		AuthCustom:       "Nothing is sent by itself: the secret goes only where the definition puts it (headers and the placeholders of a body).",
	})
	for i := range out {
		out[i].AppliesTo = []string{AdapterHTTP}
	}
	return out
}

// PaginationKindCatalog are the kinds of pagination with their meaning.
func PaginationKindCatalog() []CatalogEntry {
	out := entries(PaginationKinds(), map[string]string{
		PageNone:       "The response is the whole dataset.",
		PagePage:       "Pages are asked by a page number.",
		PageOffset:     "Pages are asked by an offset.",
		PageCursor:     "Pages are asked by the cursor the last response gave.",
		PageNextURL:    "The response says the address of the next page.",
		PageLinkHeader: "The Link header of the response says the address of the next page.",
	})
	for i := range out {
		out[i].AppliesTo = []string{AdapterHTTP}
	}
	return out
}

// SensitivityLevelCatalog are the sensitivity levels of a column.
func SensitivityLevelCatalog() []CatalogEntry {
	return entries(SensitivityLevels(), map[string]string{
		"open":         "Any reader of the KG may see the value.",
		"restricted":   "Only a reader whose grant reaches restricted values sees the value.",
		"confidential": "Only a reader whose grant reaches confidential values sees the value.",
	})
}

// The other closed lists of the fields of a source and a mapping.

// SSLModes are the modes of the TLS of a PostgreSQL connection.
func SSLModes() []string { return []string{SSLVerifyFull, SSLDisable} }

// Weekdays are the days of a window, as it names them.
func Weekdays() []string { return slices.Clone(weekdays) }

// BasisNames are the ways a value is known (feed.basis, link.basis).
func BasisNames() []string { return slices.Clone(basisNames) }

// WebhookKinds are the kinds of a receiving webhook that a build handles.
func WebhookKinds() []string { return []string{WebhookRecords} }

// WebhookAuthTypes are the ways a call of a webhook is proven.
func WebhookAuthTypes() []string {
	return []string{WebhookAuthHMAC, WebhookAuthHeaderToken, WebhookAuthBasic, WebhookAuthURLToken}
}

// WebhookProfiles are the forms of the signature of an hmac webhook.
func WebhookProfiles() []string { return []string{ProfileStandardWebhooks, ProfileBodyOnly} }

// SampleModes are the modes of a sample test of a mapping.
func SampleModes() []string { return []string{SampleModeContains, SampleModeExact} }

// DatasetKinds are the kinds of a dataset: a raw one is read from the source, a derived one is made of others by a refinement.
func DatasetKinds() []string { return []string{"raw", DatasetKindDerived} }

// ViolationActions are what a violation of an expectation does.
func ViolationActions() []string { return []string{ExpectWarn, ExpectFail} }

// LinkConditions are the conditions that find the other end of a link.
func LinkConditions() []string { return slices.Clone(SupportedConditions) }

// RangeKinds say how the To rows of an in_range link give their range.
func RangeKinds() []string { return []string{RangeCIDR, RangeSpan} }

// HTTPMethods are the methods of a request of an HTTP dataset.
func HTTPMethods() []string { return []string{MethodGet, MethodPost} }

// TokenFromKinds say where the token of a token request is read from.
func TokenFromKinds() []string { return []string{TokenFromPath, TokenFromBody} }

// TokenSendKinds say how a token goes on the requests for data.
func TokenSendKinds() []string { return []string{SendHeader, SendTemplate} }

// CredentialPlaces say where the credentials of a token request go.
func CredentialPlaces() []string { return []string{CredentialsInBody, CredentialsInBasic} }

// AdapterIDs are the ids of the adapters a source names.
func AdapterIDs() []string { return []string{AdapterFile, AdapterHTTP, AdapterPostgres, AdapterKafka} }
