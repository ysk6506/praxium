package ingest

import (
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

var adapterCodeTable []*errCode

// regAdapter adds a code of the definition of an HTTP or PostgreSQL source to its own table. The table of the codes of
// the file flow (codeTable) is the one a test of the current definitions runs through, and these codes are given only
// when a source is read for the adapters (ParseAdapterSource), so they are kept apart, as the codes of the new compile are.
func regAdapter(code string, k kernel.Code, meaning, params string) *errCode {
	ec := &errCode{code: code, kernel: k, doc: "source", meaning: meaning}
	if params != "" {
		ec.params = strings.Split(params, ",")
	}
	adapterCodeTable = append(adapterCodeTable, ec)
	return ec
}

// AdapterErrorCodes is the table of the codes only the reading of an HTTP or PostgreSQL source gives, sorted by code.
func AdapterErrorCodes() []ErrorCode {
	out := make([]ErrorCode, 0, len(adapterCodeTable))
	for _, ec := range adapterCodeTable {
		out = append(out, ErrorCode{Code: ec.code, Kernel: ec.kernel, Document: ec.doc, Meaning: ec.meaning, Params: append([]string{}, ec.params...)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

const (
	inv  = kernel.CodeInvalidValue
	unsp = kernel.CodeUnsupported
)

var (
	ecAdConnMissing   = regAdapter("source.connection.missing", inv, "An http or postgres source has no connection.", "source,adapter")
	ecAdConnNotFile   = regAdapter("source.connection.not_for_adapter", inv, "A file source has a connection, which only the http and postgres adapters read.", "source,adapter")
	ecAdFileName      = regAdapter("source.connection.file_name", inv, "The name of a file of a file source is not a plain file name of the input folder.", "source,dataset,reason")
	ecAdFileDataset   = regAdapter("source.connection.file_dataset", inv, "connection.files names a dataset the source does not define.", "source,dataset")
	ecAdConnField     = regAdapter("source.connection.field_not_for_adapter", inv, "A field of the connection belongs to the other adapter.", "source,adapter,field")
	ecAdConnRequired  = regAdapter("source.connection.field_missing", inv, "A field the connection needs is not given.", "source,adapter,field")
	ecAdBaseURL       = regAdapter("source.connection.base_url_invalid", inv, "The base address is not an http or https address of a host with a path and nothing else.", "source,reason")
	ecAdHost          = regAdapter("source.connection.host_invalid", inv, "The host is not one name or one IP address.", "source,reason")
	ecAdPort          = regAdapter("source.connection.port_invalid", inv, "The port is not between 1 and 65535.", "source,port")
	ecAdSSLMode       = regAdapter("source.connection.sslmode_invalid", inv, "The sslmode is not one of the two.", "source,sslmode,supported")
	ecAdCAPEM         = regAdapter("source.connection.ca_pem_invalid", inv, "The ca_pem is not one or more certificates in PEM form.", "source,reason")
	ecAdTLSPins       = regAdapter("source.connection.tls_pins_invalid", inv, "The pins of tls are not one to eight public key hashes in the form sha256/<base64>, or they are given together with ca_pem or for a connection without TLS.", "source,reason")
	ecAdRange         = regAdapter("source.connection.value_out_of_range", inv, "A number of the connection is outside the range it may have.", "source,field,value,min,max")
	ecAdHeader        = regAdapter("source.connection.header_not_allowed", inv, "A header of the connection or of the authentication is not a valid name, is one the product sets itself or that servers log, or has a bad value or a bad source.", "source,header,reason")
	ecAdAuthKind      = regAdapter("source.auth.kind_unsupported", unsp, "The kind of the authentication is not one of the six.", "source,kind,supported")
	ecAdAuthMissing   = regAdapter("source.auth.field_missing", inv, "A field the kind of the authentication needs is not given.", "source,kind,field")
	ecAdAuthNot       = regAdapter("source.auth.field_not_for_kind", inv, "A field of the authentication is not read by its kind.", "source,kind,field")
	ecAdSecretID      = regAdapter("source.credential.secret_id_invalid", inv, "The id of a secret does not follow the grammar of an id.", "source,field,id,pattern,max_length")
	ecAdTokenReq      = regAdapter("source.auth.token_request_invalid", inv, "The request that gives a token, or how its token is read and sent, has a path or address, a certificate authority, headers, a format, a body or a value that is not valid.", "source,field,reason")
	ecAdHeaderFrom    = regAdapter("source.auth.header_source_invalid", inv, "An entry of the headers of the authentication does not say where its value comes from as token or credential.<field>, or takes the token from a kind that has none.", "source,header,reason")
	ecAdKindsMixed    = regAdapter("source.auth.secret_fields_invalid", inv, "The authentication and the bodies ask for fields that are of two kinds of secret, or a field the kind of the authentication does not have.", "source,field")
	ecAdSendsNothing  = regAdapter("source.auth.sends_nothing", inv, "The kind custom sends nothing by itself and no entry of its headers and no body has a value of the secret to send.", "source,kind,field")
	ecAdTokenUse      = regAdapter("source.auth.token_use_invalid", inv, "Where the token is read from (token_from, token_path) or how it is sent (send and what goes with it) is not valid, or the token goes nowhere.", "source,field,reason")
	ecAdPlaceholder   = regAdapter("source.auth.placeholder_invalid", inv, "A text has a {{credential.<field>}} or {{auth.token}} inside it where the whole value has to be the placeholder.", "source,field,value")
	ecAdElsewhere     = regAdapter("source.placeholder.not_allowed_here", inv, "A {{credential.<field>}} or {{auth.token}} is written where it may not be: in an address, in a name, in a text that is not a whole value of a body, or where the authentication gives none.", "source,field")
	ecAdBraces        = regAdapter("source.text.braces_not_allowed", inv, "A text has a { or a } that is not written as {{ or }}; no variable is defined yet.", "source,field")
	ecAdPathBad       = regAdapter("source.path.invalid", inv, "A path into a record or a response is not a path.", "source,dataset,field,path,reason")
	ecAdPathUnsup     = regAdapter("source.path.unsupported", unsp, "A path uses a notation that is written down and not read yet ([*] or [?name=value]).", "source,dataset,field,path,notation")
	ecAdDsParser      = regAdapter("source.dataset.parser_not_for_adapter", inv, "A dataset of an http or postgres source has a parser; its records are JSON objects already.", "source,dataset,adapter")
	ecAdDsField       = regAdapter("source.dataset.field_not_for_adapter", inv, "A field of the dataset belongs to another adapter.", "source,dataset,adapter,field")
	ecAdFormat        = regAdapter("source.response_format_invalid", inv, "The response_format of a dataset is not json or json_lines.", "source,dataset,response_format,supported")
	ecAdFormatPage    = regAdapter("source.response_format_pagination", inv, "A dataset whose response_format is json_lines has a pagination that is not none; an export that is streamed is read in one response.", "source,dataset,kind")
	ecAdExpand        = regAdapter("source.dataset.expand_invalid", inv, "missing_array or max_elements of a dataset is not valid or has no [*] in the records_path to belong to, or the natural key reads a place in an array or the outer record only.", "source,dataset,field,reason,value,min,max")
	ecAdRequest       = regAdapter("source.dataset.request_missing", inv, "A dataset of an http source has no request.", "source,dataset")
	ecAdMethod        = regAdapter("source.request.method_invalid", inv, "The method of the request is not GET or POST.", "source,dataset,method,supported")
	ecAdPostRead      = regAdapter("source.request.post_not_declared", inv, "A dataset reads with POST and does not say post_reads; a POST among the steps of a dataset is the dataset's to say, and among the steps of a read the read's.", "source,dataset")
	ecAdBodyPost      = regAdapter("source.request.body_needs_post", inv, "A body, or a cursor sent in the body, is given for a request that is not a POST.", "source,dataset")
	ecAdTransform     = regAdapter("source.transform_invalid", inv, "The transform of a column has more than three steps, a step that is none of the operations or has an argument it does not take or lacks one it needs, a pattern that is not a regular expression (RE2), or a column that has a constant value or is not of an http or postgres dataset.", "source,dataset,column,step,reason")
	ecAdStepsInvalid  = regAdapter("source.steps_invalid", inv, "The steps of a dataset or of a read are not valid: more than five, a step with no id or a repeated one, a step that names none, or steps together with a request, a records_path, a pagination or a parent of the dataset.", "source,dataset,read,field,reason")
	ecAdFromInvalid   = regAdapter("source.from_values_invalid", inv, "What a step takes from the step before it is not valid: nothing on a step that needs values, something on the first step, more than 16 names, a name or a path that is not read, or a transform of a name that has none of the values or has an operation that cannot be used.", "source,dataset,read,field,reason")
	ecAdReadInvalid   = regAdapter("source.read_invalid", inv, "A read of the source is not valid, or a dataset names a read the source does not have.", "source,dataset,read,field,reason")
	ecAdFollowInvalid = regAdapter("source.request.follow_invalid", inv, "The follow of a request is not exactly one value of the step before (\"{from.name}\"), is given with a path, or is on a request that takes no values.", "source,dataset,field,reason")
	ecAdFollowScope   = regAdapter("source.connection.follow_scope_invalid", inv, "The follow_scope of the connection is neither base_path nor origin.", "source,value,allowed")
	ecAdReqFormat     = regAdapter("source.request.format_invalid", inv, "The format of the body of a request is not json or form, is a form for a request that is not a POST, or a form body or a page parameter in a form cannot be written as a form (a value that is an object or a list in a list, a name with a dot).", "source,dataset,field,reason")
	ecAdReqPath       = regAdapter("source.request.path_invalid", inv, "The path of a request is not a path under the base address.", "source,dataset,field,reason")
	ecAdPageKind      = regAdapter("source.pagination.kind_unsupported", unsp, "The kind of the pagination is not one of the six.", "source,dataset,kind,supported")
	ecAdPageMissing   = regAdapter("source.pagination.field_missing", inv, "A field the kind of the pagination needs is not given.", "source,dataset,kind,field")
	ecAdPageNot       = regAdapter("source.pagination.field_not_for_kind", inv, "A field of the pagination is not read by its kind.", "source,dataset,kind,field")
	ecAdPageRange     = regAdapter("source.pagination.value_out_of_range", inv, "A number of the pagination is outside the range it may have.", "source,dataset,field,value,min,max")
	ecAdPageParam     = regAdapter("source.pagination.param_invalid", inv, "The name of a parameter of the pagination is not a name, or is the name of a parameter the query already has.", "source,dataset,field,reason")
	ecAdTableSQL      = regAdapter("source.dataset.table_or_sql", inv, "A dataset of a postgres source has both table and sql, or neither.", "source,dataset,reason")
	ecAdTable         = regAdapter("source.dataset.table_invalid", inv, "The table is not a name, or a schema and a name, of plain identifiers.", "source,dataset,table")
	ecAdSQL           = regAdapter("source.dataset.sql_invalid", inv, "The statement is empty or has a character a statement cannot have.", "source,dataset,reason")
	ecAdIncremental   = regAdapter("source.dataset.incremental_invalid", inv, "A dataset received as incremental has no valid incremental block (the cursor column, its kind, the parameter it is sent in, the overlap, full_every), or has one without that receive mode, or is not one an incremental read can be for.", "source,dataset,field,reason")
	ecAdCollation     = regAdapter("source.dataset.key_collation_invalid", inv, "The key_collation is not a name of plain identifiers.", "source,dataset,key_collation")

	// The datasets that ask with the values of another dataset (ADR-0111).
	ecAdParentInvalid         = regAdapter("source.parent_invalid", inv, "The parent block of a dataset, or on_not_found, is not valid: a field is empty, outside its range or not one of its values, or a transform of a name that has none of the values or has an operation that cannot be used.", "source,dataset,field,reason")
	ecAdParentUnknown         = regAdapter("source.parent_unknown", inv, "The parent of a dataset is no dataset of the same source.", "source,dataset,parent")
	ecAdParentDepth           = regAdapter("source.parent_depth", inv, "The parent of a dataset has a parent of its own; one level is read.", "source,dataset,parent")
	ecAdParentCycle           = regAdapter("source.parent_cycle", inv, "A dataset is its own parent, or two datasets are each other's.", "source,dataset,parent")
	ecAdParentTemplateUnknown = regAdapter("source.parent_template_unknown", inv, "A request has a {parent.<name>} that parent.values does not declare.", "source,dataset,field,name")
	ecAdParentTemplatePlace   = regAdapter("source.parent_template_place", inv, "A {parent.<name>} is where it may not be: a batch of values in the path or in a part of a text, or a variable with other text in a value of the body.", "source,dataset,field,reason")
	ecAdParentValueUnused     = regAdapter("source.parent_value_unused", inv, "A value declared in parent.values is used by no place of the request.", "source,dataset,name")
	ecAdBatchInvalid          = regAdapter("source.batch_invalid", inv, "The batch of values is not valid: its size, its separator, the value it joins, or the match that says which value an answer record is for.", "source,dataset,field,reason")
	ecAdCollectHelperMapped   = regAdapter("source.collect_helper_mapped", inv, "A dataset with collect false has columns, a natural key or a rule of deletion, which only a dataset that makes rows has.", "source,dataset,field")
)
