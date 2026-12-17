package queryexec

import (
	"sort"
	"strings"
)

// What a query may call and cast to is an allow list (ADR-0252). A name that is not on a list below is refused, whatever else is true of it: a list of refusals
// is complete only until the next version of the database adds a function, and the functions that tell about the server (the account, the roles, the names of the
// tables of every KG) are many, and they are written in more ways than a list of refusals can follow (a quoted name, a cast to a type that turns a number into
// a name, a keyword that stands for a function). The lists hold what a read of a KG needs: strings, numbers, dates and times, aggregates, windows, JSON, arrays and
// the conditionals. A function that takes the name of a role, of a table, of a type or of a setting, and a function that answers about the server, is not on them.
//
// The two lists are written as text, one line to a group, so that the page that tells a person what may be used (query-execution.md 2.3) can be compared with
// them by a test: the page and the code say the same thing.

// functionGroup is a line of the list of functions: the name of the group, and the names in it.
type functionGroup struct{ title, names string }

var functionGroups = []functionGroup{
	{"string", `ascii bit_length btrim char_length character_length chr concat concat_ws format initcap left length lower lpad ltrim md5 normalize octet_length overlay
		position quote_ident quote_literal quote_nullable regexp_count regexp_instr regexp_like regexp_match regexp_matches regexp_replace regexp_split_to_array
		regexp_split_to_table regexp_substr repeat replace reverse right rpad rtrim split_part starts_with string_to_array string_to_table strpos substr substring
		translate trim unistr upper to_hex encode decode sha224 sha256 sha384 sha512 to_ascii convert_from`},
	{"search", `array_to_tsvector numnode phraseto_tsquery plainto_tsquery setweight strip to_tsquery to_tsvector ts_headline ts_rank ts_rank_cd tsvector_to_array websearch_to_tsquery`},
	{"number", `abs cbrt ceil ceiling degrees div exp factorial floor gcd lcm ln log log10 min_scale mod pi power radians round scale sign sqrt trim_scale trunc width_bucket
		sin cos tan cot asin acos atan atan2 sinh cosh tanh asinh acosh atanh bit_count get_bit get_byte random random_normal gen_random_uuid`},
	{"format", `to_char to_number to_date to_timestamp to_json to_jsonb`},
	{"time", `now clock_timestamp statement_timestamp transaction_timestamp current_time current_timestamp localtime localtimestamp age date_part date_trunc
		date_bin extract isfinite justify_days justify_hours justify_interval make_date make_interval make_time make_timestamp make_timestamptz timezone`},
	{"aggregate", `array_agg avg bit_and bit_or bit_xor bool_and bool_or count every json_agg jsonb_agg json_object_agg jsonb_object_agg string_agg max min sum any_value
		corr covar_pop covar_samp regr_avgx regr_avgy regr_count regr_intercept regr_r2 regr_slope regr_sxx regr_sxy regr_syy stddev stddev_pop stddev_samp variance var_pop
		var_samp mode percentile_cont percentile_disc rollup cube grouping`},
	{"window", `row_number rank dense_rank percent_rank cume_dist ntile lag lead first_value last_value nth_value`},
	{"json", `row_to_json array_to_json json_build_object json_build_array jsonb_build_object jsonb_build_array json_object jsonb_object json_array_elements
		jsonb_array_elements json_array_elements_text jsonb_array_elements_text json_array_length jsonb_array_length json_each jsonb_each json_each_text jsonb_each_text
		json_extract_path jsonb_extract_path json_extract_path_text jsonb_extract_path_text json_object_keys jsonb_object_keys json_to_record jsonb_to_record
		json_to_recordset jsonb_to_recordset json_strip_nulls jsonb_strip_nulls jsonb_set jsonb_set_lax jsonb_insert jsonb_pretty json_typeof jsonb_typeof jsonb_path_exists
		jsonb_path_match jsonb_path_query jsonb_path_query_array jsonb_path_query_first jsonb_path_exists_tz jsonb_path_match_tz jsonb_path_query_tz
		jsonb_path_query_array_tz jsonb_path_query_first_tz jsonb_exists jsonb_exists_any jsonb_exists_all`},
	{"array", `array_append array_cat array_dims array_fill array_length array_lower array_ndims array_position array_positions array_prepend array_remove array_replace
		array_to_string array_upper cardinality trim_array unnest generate_subscripts generate_series`},
	{"condition", `coalesce nullif greatest least cast num_nonnulls num_nulls`},
	{"network", `abbrev broadcast family host hostmask masklen netmask network set_masklen`},
	{"value", `pg_typeof pg_size_pretty pg_column_size current_setting`},
}

// allowedFunctions are the names of the list as a set. current_setting is on it for the page; the screen lets it through only for the settings of the run (ownSettings).
var allowedFunctions = wordSet(functionGroups)

// typeGroups are the types a query may cast to or write a constant of: plain scalar types, the date and time types, JSON, and the network types. An array of
// them is written with brackets. Not an oid, not a type that is a name of something in the catalog (reg*), not a name of a type of a schema: the type is looked up in
// the catalog by the name, and a number cast to such a type is turned back into a name.
var typeGroups = []functionGroup{
	{"number", `bool boolean smallint int2 int int4 integer int8 bigint real float4 float8 float double numeric decimal dec money`},
	{"text", `text varchar char character bpchar national nchar bytea uuid bit varbit tsvector tsquery`},
	{"time", `date time timetz timestamp timestamptz interval`},
	{"json", `json jsonb jsonpath`},
	{"network", `inet cidr macaddr macaddr8`},
}

var allowedTypes = wordSet(typeGroups)

func wordSet(groups []functionGroup) map[string]bool {
	out := map[string]bool{}
	for _, g := range groups {
		for _, n := range strings.Fields(g.names) {
			out[n] = true
		}
	}
	return out
}

// AllowedFunctions are the names of the functions a query may call, in order. A page that tells people what a query may use is compared with this list by a test.
func AllowedFunctions() []string { return sortedWords(allowedFunctions) }

// AllowedTypes are the names of the types a query may cast to or write a constant of, in order.
func AllowedTypes() []string { return sortedWords(allowedTypes) }

func sortedWords(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// keywords are the words of the language that stand before a parenthesis or before a text constant without being the name of a function or of a type: AND (, IN (,
// LIKE 'x', ZONE 'UTC'. They are the reserved words of the language and the few other words that are used so; every one of them is a word that a function or a type
// cannot be called without quotes, or one that no function of the system is called. A word of the language that a function or a type is also called (left, right, the
// types of the date) is on a list above and not here, and a word that stands for a value of the server (current_user) is not here and is refused (valueKeywords).
var keywords = wordSet([]functionGroup{{"", `all analyse analyze and any array as asc asymmetric authorization between binary both by case check collate column concurrently
	constraint cross default deferrable desc distinct do else end escape except exists fetch filter for foreign freeze from full group having ilike in initially inner
	intersect into is isnull join lateral leading like limit materialized natural not notnull null nulls offset on only or order ordinality outer over overlaps partition
	placing precision primary references returning row select similar some symmetric tablesample then to trailing union unique unknown using values variadic varying
	verbose when where window with within without zone true false at following preceding unbounded rows range groups first last ties no others current of sets`}})

// valueKeywords are the words of the language that stand for a value of the server without a parenthesis: the name of the account, of the role, of the database, of
// the schema. A query that wrote one of them would learn what a name of the system is called; they are refused (the date and time words are not here: they tell the time).
var valueKeywords = wordSet([]functionGroup{{"", `current_user session_user current_role user current_catalog current_schema system_user`}})

// docPointer is where a refusal sends a person who used a name that is not on a list.
const docPointer = "docs/design-docs/query-execution.md section 2.3"

// configFunctions are the functions of the list whose first argument may be the name of a text search configuration (regconfig): a text constant that is given there is
// looked up in the catalog by its name, and the answer (found, or a schema that is not there) would tell about the schemas of the server. They are let through with a
// constant that names one of the configurations of the system, and with none (the configuration of the run).
var configFunctions = wordSet([]functionGroup{{"", `to_tsvector to_tsquery plainto_tsquery phraseto_tsquery websearch_to_tsquery ts_headline`}})

// searchConfigs are the text search configurations that the database brings with it.
var searchConfigs = wordSet([]functionGroup{{"", `simple arabic armenian basque catalan danish dutch english finnish french german greek hindi hungarian indonesian irish italian
	lithuanian nepali norwegian portuguese romanian russian serbian spanish swedish tamil turkish yiddish`}})

// tableSamples are the methods of TABLESAMPLE, which are written like the call of a function.
var tableSamples = wordSet([]functionGroup{{"", `system bernoulli`}})
