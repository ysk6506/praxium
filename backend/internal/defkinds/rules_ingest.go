package defkinds

import (
	"maps"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// ingestRules are what the Go types of the source and mapping documents do not say: the sentence of a field that has no comment, the values a
// field is limited to (taken from the lists of the ingestion, so that a build and its contract have one list) and the defaults.
func ingestRules() map[string]rule {
	all := map[string]rule{}
	for _, part := range []map[string]rule{sourceRules(), stepRules(), datasetRules(), mappingRules(), expectationRules()} {
		maps.Copy(all, part)
	}
	return all
}

// idForm is what an id of a definition is made of.
const idForm = "A name of letters, digits and _ . : / # @ + -, which other definitions use to refer to it."

func sourceRules() map[string]rule {
	return map[string]rule{
		// source
		"ingest.Source.id":           {Describe: "The id of the source; it is the name of its item and what datasets, mappings and runs refer to. " + idForm},
		"ingest.Source.name":         {Describe: "A name to show."},
		"ingest.Source.adapter":      {Describe: "The adapter that reads the source (GET /v1/adapters).", Enum: ingest.AdapterIDs()},
		"ingest.Source.collector":    {Describe: "The id of the collector that pushes the records of the source, when something outside pushes them."},
		"ingest.Source.version":      {Default: 1, Min: num(1), Max: num(1)},
		"ingest.Source.rank":         {Min: num(0), Default: 0},
		"ingest.Source.disabled":     {Default: false},
		"ingest.Source.datasets":     {Describe: "The datasets the source gives."},
		"ingest.Source.connection":   {},
		"ingest.Connection.base_url": {},
		// connection
		"ingest.Connection.requests_per_second":       {Describe: "The most requests a second the reader makes to the source."},
		"ingest.Connection.max_concurrent_requests":   {Describe: "The most requests that are on their way to the source at once, from 1 to 8; 1 sends them one at a time.", Min: num(1), Max: num(8), Default: 1},
		"ingest.Connection.follow_scope":              {Describe: "How far a link the source gave may be followed: base_path (the default) is the places under the path of base_url, origin is the whole server of base_url. A link to another server is never followed.", Enum: ingest.FollowScopes(), Default: "base_path"},
		"ingest.Connection.headers":                   {Describe: "Headers sent with every request, as texts. A header that carries a secret is set in auth, not here."},
		"ingest.Connection.auth":                      {Describe: "How the source is signed in to."},
		"ingest.Connection.max_run_seconds":           {Describe: "The longest, in seconds, the reading of one run of the source may take."},
		"ingest.Connection.port":                      {Describe: "The port of the database.", Min: num(1), Max: num(65535)},
		"ingest.Connection.database":                  {Describe: "The name of the database."},
		"ingest.Connection.credential":                {Describe: "The secret that holds the user name and the password of the database, by reference."},
		"ingest.Connection.sslmode":                   {Describe: "How the TLS of the connection is judged: verify-full verifies the chain, the name and the dates; disable uses no TLS.", Enum: ingest.SSLModes(), Default: ingest.SSLVerifyFull},
		"ingest.Connection.connect_timeout_seconds":   {Describe: "How long, in seconds, a connection may take to open."},
		"ingest.Connection.statement_timeout_seconds": {Describe: "How long, in seconds, one statement may run."},
		"ingest.Connection.lock_timeout_seconds":      {Describe: "How long, in seconds, a statement may wait for a lock."},
		"ingest.SecretRef.secret_id":                  {Describe: "The id of a secret of the server (GET /v1/secrets). A definition holds the id and never the value."},
		"ingest.Auth.kind":                            {Describe: "How the source is signed in to; it says which of the other fields are read.", Enum: ingest.AuthKinds()},
		"ingest.Auth.credential":                      {Describe: "The secret that holds the token or the password, by reference."},
		"ingest.Auth.prefix":                          {Describe: "For the kind header: the text before the token in the header."},
		"ingest.Auth.token_path":                      {Describe: "For the kind token_request: where the token is in the answer, a path into the JSON."},
		"ingest.Auth.send_header":                     {Describe: "For the kind token_request: the name of the header the token is sent in."},
		"ingest.Auth.send":                            {Enum: ingest.TokenSendKinds(), Default: ingest.SendHeader},
		"ingest.Auth.token_from":                      {Enum: ingest.TokenFromKinds(), Default: ingest.TokenFromPath},
		"ingest.TokenRequest.url":                     {Describe: "The whole address of the token request (https:// or http://, a path and nothing else); one of path and url is given."},
		"ingest.TokenRequest.format":                  {Describe: "The format of the body of the request: json (the default) or form.", Enum: strs("json", "form")},
		"ingest.TokenRequest.credentials_in":          {Describe: "Where the credentials go: in the body, or in an Authorization: Basic header.", Enum: ingest.CredentialPlaces(), Default: ingest.CredentialsInBody},
		"ingest.TokenRequest.body":                    {Describe: "The body of the request; a value that is exactly {{credential.<field>}} is replaced by that field of the secret."},
		"ingest.SecretHeader.name":                    {Describe: "The name of the header."},
		"ingest.SecretHeader.from":                    {Describe: "Where the value comes from: credential.<field> of the secret, or token."},
		"ingest.SecretHeader.prefix":                  {Describe: "The text before the value."},
		"ingest.Schedule.every":                       {Describe: "How often the server runs the source by itself, as a duration such as 15m, 6h or 1d."},
		"ingest.Schedule.apply":                       {Describe: "What a scheduled run does with what it reads: whether it is applied by itself or waits for a person to confirm."},
		"ingest.Push.enabled":                         {Describe: "Whether something outside may push the records of the source.", Default: false},
		"ingest.Push.dedupe_window":                   {Describe: "How long, as a duration, a record that was pushed twice is taken as one."},
		// kafka (ADR-0231)
		"ingest.Kafka.start":          {Enum: ingest.KafkaStarts(), Default: ingest.KafkaStartEarliest},
		"ingest.KafkaSASL.mechanism":  {Describe: "How the consumer signs in to the brokers.", Enum: ingest.KafkaMechanisms()},
		"ingest.KafkaSASL.credential": {Describe: "The secret (kind password) that holds the user name and the password, by reference."},
		// dataset
		"ingest.Dataset.name":            {Describe: "A name to show."},
		"ingest.Dataset.kind":            {Describe: "raw: read from the source; derived: made of other datasets by a refinement.", Enum: ingest.DatasetKinds(), Default: "raw"},
		"ingest.Dataset.receive_mode":    {Describe: "How a run reads the dataset.", Enum: ingest.ReceiveModes(), Default: ingest.ReceiveSnapshot},
		"ingest.Dataset.parser":          {Describe: "How the file or the response is parsed (GET /v1/catalog/parsers).", Enum: ingest.ParserIDs()},
		"ingest.Dataset.natural_key":     {Describe: "The columns whose values together name a record of the dataset; no two records have the same key."},
		"ingest.Dataset.deletion":        {Describe: "What a record that a whole read does not give again becomes.", Enum: ingest.DeletionRules(), Default: ingest.DeletionAbsentInFull},
		"ingest.Dataset.columns":         {Describe: "The columns of the dataset."},
		"ingest.Dataset.delimiter":       {Default: "comma"},
		"ingest.Dataset.records_path":    {Describe: "Where in the response the records are, a dotted path into the JSON; [*] opens an array inside each record."},
		"ingest.Dataset.pagination":      {Describe: "How the pages of the response go."},
		"ingest.Dataset.post_reads":      {Describe: "Whether the dataset is read with POST.", Default: false},
		"ingest.Dataset.max_elements":    {Describe: "The most elements one record may have when the records_path opens an array inside each record.", Default: ingest.DefaultMaxElements, Min: num(1), Max: num(ingest.MaxElementsCeiling)},
		"ingest.Dataset.parent":          {Describe: "The dataset whose values this dataset's request asks with (a dataset that has one is read once for each value)."},
		"ingest.Dataset.on_not_found":    {Describe: "What a 404 for one value of the parent is: skip passes it over.", Enum: strs(ingest.OnNotFoundSkip)},
		"ingest.Dataset.sql":             {Describe: "For a PostgreSQL source: one statement that reads the dataset; table is the other way to say it."},
		"ingest.Dataset.key_collation":   {Describe: "For a PostgreSQL source: the collation the natural key is ordered by, when it is not the column's own."},
		"ingest.Dataset.response_format": {Enum: ingest.ResponseFormats(), Default: ingest.ResponseJSON},
		"ingest.Dataset.missing_array":   {Enum: ingest.MissingArrayRules(), Default: ingest.MissingSeenOnly},
	}
}

func datasetRules() map[string]rule {
	return map[string]rule{
		"ingest.Column.name":                 {Describe: "The name of the column, which mappings and refinements refer to."},
		"ingest.Column.paths":                {Describe: "Where the value is: the header names of a CSV file or the dotted paths into a JSON record; the first that exists is used."},
		"ingest.Column.optional":             {Describe: "Whether the column may be missing from the file.", Default: false},
		"ingest.Column.sensitivity":          {Enum: ingest.SensitivityLevels(), Default: "open"},
		"ingest.Expectation.kind":            {Describe: "What is expected (GET /v1/catalog/expectation-kinds).", Enum: expectationKindIDs()},
		"ingest.Expectation.column":          {Describe: "The column the expectation is about."},
		"ingest.Expectation.values":          {Describe: "The values that are allowed (one_of) or the columns the dataset has to have (shape)."},
		"ingest.Expectation.min":             {Describe: "The fewest records (min_records)."},
		"ingest.Expectation.max":             {Describe: "The most records (max_records)."},
		"ingest.Expectation.to":              {Describe: "The highest value (in_range); left out, there is no upper bound."},
		"ingest.Expectation.value_type":      {Describe: "The name of the value type of the model the values are of (matches_value_type)."},
		"ingest.Expectation.references":      {Describe: "The column of another dataset of the source that the values are among (references)."},
		"ingest.Expectation.on_violation":    {Describe: "What a violation does to the run.", Enum: ingest.ViolationActions(), Default: ingest.ExpectWarn},
		"ingest.ExpectRef.dataset":           {Describe: "The id of the dataset."},
		"ingest.ExpectRef.column":            {Describe: "The name of the column."},
		"ingest.SheetOptions.index":          {Describe: "The place of the sheet in the workbook, from 1; name is the other way to say which sheet."},
		"ingest.SheetOptions.header_rows":    {Describe: "How many rows from the first row of the table are the header, which is the names of the columns."},
		"ingest.Request.method":              {Describe: "The method of the request; a dataset reads with GET unless post_reads says POST.", Enum: ingest.HTTPMethods(), Default: ingest.MethodGet},
		"ingest.Request.path":                {Describe: "The path of the request under the base address of the connection."},
		"ingest.Request.query":               {Describe: "The query parameters of the request, as texts."},
		"ingest.Request.body":                {Describe: "The body of a POST request, a JSON object. For the format form it is a flat map of texts, numbers, booleans and lists of those (a list sends its name once for each value)."},
		"ingest.Request.format":              {Describe: "How the body is written on the wire: as JSON, or as a form (application/x-www-form-urlencoded) for an API that takes a form only.", Enum: ingest.RequestFormats(), Default: ingest.FormatJSON},
		"ingest.Pagination.kind":             {Describe: "How the pages are asked; it says which of the other fields are read (GET /v1/catalog/pagination-kinds).", Enum: ingest.PaginationKinds()},
		"ingest.Pagination.page_param":       {Describe: "For the kind page: the name of the parameter that carries the page number."},
		"ingest.Pagination.offset_param":     {Describe: "For the kind offset: the name of the parameter that carries the offset."},
		"ingest.Pagination.size_param":       {Describe: "The name of the parameter that carries the size of a page."},
		"ingest.Pagination.size":             {Describe: "The size of a page.", Min: num(1)},
		"ingest.Pagination.first_page":       {Describe: "For the kind page: the number of the first page, 0 or 1.", Min: num(0), Max: num(1), Default: 1},
		"ingest.Pagination.total_path":       {Describe: "Where the response tells the total number of records (optional)."},
		"ingest.Pagination.cursor_param":     {Describe: "For the kind cursor: the name of the parameter that carries the cursor."},
		"ingest.Pagination.cursor_in":        {Describe: "For the kind cursor: where the cursor goes, in the query or in the body of a POST (params_in is the newer way to say it).", Enum: ingest.CursorPlaces(), Default: ingest.CursorInQuery},
		"ingest.Pagination.params_in":        {Enum: ingest.CursorPlaces(), Default: ingest.CursorInQuery},
		"ingest.Pagination.next_cursor_path": {Describe: "For the kind cursor: where the response gives the cursor of the next page."},
		"ingest.Pagination.next_path":        {Describe: "For the kind next_url: where the response gives the address of the next page."},
		"ingest.Pagination.rel":              {Describe: "For the kind link_header: the rel of the link to the next page.", Default: "next"},
		"ingest.Parent.values":               {Describe: "The column of the parent dataset whose values the request asks with."},
		"ingest.Batch.size":                  {Describe: "How many values go in one request."},
		"ingest.Batch.separator":             {Describe: "The text that separates the values of one request."},
		"ingest.Batch.match":                 {Describe: "How a record of a batch answer is matched to its value."},
		"ingest.Parent.max_seconds":          {Describe: "The longest, in seconds, the reading of the dataset may take."},
		"ingest.Incremental.cursor":          {Describe: "The column that grows when a row changes (a modification time, or a number that goes up with each change)."},
		"ingest.Incremental.kind":            {Describe: "The kind of the cursor.", Enum: ingest.CursorKinds(), Default: ingest.CursorTime},
		"ingest.Incremental.param":           {Describe: "For an HTTP source: the parameter the cursor is asked with."},
		"ingest.Incremental.in":              {Describe: "For an HTTP source: where the parameter goes.", Enum: ingest.CursorPlaces(), Default: ingest.CursorInQuery},
		"ingest.Incremental.overlap":         {Describe: "For a time cursor: how much before the cursor a read starts, as a duration, for a source that shows a row some time after its time."},
		"ingest.Incremental.full_every":      {Describe: "How old the last whole read may be before the next read is a whole one again, as a duration.", Default: "168h"},
	}
}

func mappingRules() map[string]rule {
	return map[string]rule{
		"ingest.Limits.max_uncompressed_bytes": {Describe: "The most bytes a workbook may have unpacked."},
		"ingest.Limits.max_rows_per_sheet":     {Describe: "The most rows of a sheet."},
		"ingest.Limits.max_columns_per_sheet":  {Describe: "The most columns of a sheet."},
		"ingest.Limits.max_cell_chars":         {Describe: "The most characters of a cell."},
		"ingest.Limits.max_shared_strings":     {Describe: "The most shared strings of a workbook."},
		"ingest.Webhook.id":                    {Describe: "The id of the webhook, in the address a call is sent to. " + idForm},
		"ingest.Webhook.kind":                  {Describe: "What a call of the webhook does.", Enum: ingest.WebhookKinds()},
		"ingest.WebhookAuth.type":              {Describe: "How a call is proven.", Enum: ingest.WebhookAuthTypes()},
		"ingest.Webhook.auth":                  {Describe: "How a call is proven."},
		"ingest.WebhookLimits.rate_per_second": {Describe: "The most calls a second.", Default: ingest.DefaultWebhookRate, Min: num(1), Max: num(ingest.MaxWebhookRate)},
		"ingest.WebhookLimits.burst":           {Describe: "The most calls at once.", Default: ingest.DefaultWebhookBurst, Min: num(1), Max: num(ingest.MaxWebhookBurst)},
		"ingest.WebhookLimits.body_bytes":      {Describe: "The most bytes of the body of a call.", Default: ingest.DefaultWebhookBodyBytes, Min: num(1), Max: num(ingest.MaxWebhookBodyBytes)},
		"ingest.Webhook.limits":                {Describe: "The limits of the calls; an unset one is the default."},
		"ingest.WebhookAuth.profile":           {Enum: ingest.WebhookProfiles()},
		"ingest.Window.days":                   {Describe: "The days the window is on; none is every day.", ItemEnum: ingest.Weekdays()},
		"ingest.Window.from":                   {Describe: "The time of day, UTC, the window opens: HH:MM.", Pattern: `^[0-9]{2}:[0-9]{2}$`},
		"ingest.Window.to":                     {Describe: "The time of day, UTC, the window closes: HH:MM.", Pattern: `^[0-9]{2}:[0-9]{2}$`},
		// mapping
		"ingest.Mapping.links":       {Describe: "The link definitions: each makes the links of one link type from two feeds."},
		"ingest.Mapping.version":     {Default: 1, Min: num(1), Max: num(1)},
		"ingest.Mapping.id":          {Describe: "The id of the mapping, the name of its item; it may be left out in a request, where the name of the item takes its place. " + idForm},
		"ingest.Mapping.refinements": {Describe: "The refinements that tidy the rows of a dataset before the feeds read them."},
		"ingest.Mapping.feeds":       {Describe: "The feeds: each makes the objects of one type from the rows of one dataset."},
		"ingest.Refinement.id":       {Describe: "The id of the refinement. A feed or another refinement reads it by this id as it reads a dataset. " + idForm},
		"ingest.Refinement.input":    {Describe: "The id of the dataset or the refinement whose rows are tidied."},
		"ingest.Refinement.ops":      {Describe: "The operations, in order (GET /v1/catalog/refinement-ops)."},
		"ingest.Op.op":               {Describe: "The operation; it says which of the other fields are read (GET /v1/catalog/refinement-ops).", Enum: ingest.SupportedOps},
		"ingest.Op.column":           {Describe: "The column the operation reads or changes."},
		"ingest.Op.in":               {Describe: "filter: keep the rows whose cell is one of these."},
		"ingest.Op.not_in":           {Describe: "filter: keep the rows whose cell is none of these."},
		"ingest.Op.not_empty":        {Describe: "filter: keep the rows whose cell is not empty.", Default: false},
		"ingest.Op.value":            {Describe: "fill_empty: the value an empty cell becomes."},
		"ingest.Op.function":         {Describe: "replace: the function of the closed list (GET /v1/catalog/pure-functions).", Enum: ingest.PureFunctions()},
		"ingest.Op.map":              {Describe: "replace with the function map: the new value for each old one."},
		"ingest.Op.default":          {Describe: "lookup_replace: what a cell that the table does not have becomes; without it the cell stays."},
		"ingest.Op.inputs":           {Describe: "union: the ids of the datasets whose rows are put after the refinement's own."},
		"ingest.JoinOn.left":         {Describe: "The column of the left input."},
		"ingest.JoinOn.right":        {Describe: "The column of the right input."},
		"ingest.Op.on":               {Describe: "join: the pairs of columns the two inputs are matched on."},
		"ingest.Op.kind":             {Describe: "join: inner keeps the rows that have a match, left keeps every row of the left input.", Enum: ingest.JoinKinds(), Default: ingest.JoinInner},
		"ingest.Op.group_by":         {Describe: "pivot: the columns whose values make a row of the result."},
		"ingest.Op.pivot_column":     {Describe: "pivot: the column whose values become columns."},
		"ingest.Op.value_column":     {Describe: "pivot: the column whose values fill the new columns."},
		"ingest.Op.pivot_values":     {Describe: "pivot: the values of the pivot column that become columns."},
		"ingest.Op.order_by":         {Describe: "dedupe: the column the rows that are the same are ordered by before one is kept."},
		"ingest.Op.keep":             {Describe: "dedupe: which of the rows that are the same is kept.", Enum: ingest.KeepRules(), Default: ingest.KeepLast},
		"ingest.Feed.id":             {Describe: "The id of the feed. " + idForm},
		"ingest.Feed.dataset":        {Describe: "The id of the dataset or the refinement the feed reads."},
		"ingest.Feed.object_type":    {Describe: "The id of the object type of the model the feed makes objects of (GET /v1/object-types)."},
	}
}

func expectationRules() map[string]rule {
	return map[string]rule{
		"ingest.AttrMap.attribute":         {Describe: "The name of the attribute of the object type."},
		"ingest.AttrMap.column":            {Describe: "The column whose value the attribute takes."},
		"ingest.AttrMap.rank":              {Describe: "Which feed wins when two give a value: the lower first.", Min: num(0), Default: 0},
		"ingest.Feed.attributes":           {Describe: "Which column gives which attribute."},
		"ingest.Feed.identity":             {Describe: "The keys that say which object a row is, in the order they are tried."},
		"ingest.IdentityMap.key_name":      {Describe: "The name of the identity key of the object type, when the type has more than one."},
		"ingest.IdentityMap.scheme":        {Describe: "The identifier scheme of the key (GET /v1/identifier-schemes); with it, column gives the identifier."},
		"ingest.IdentityMap.column":        {Describe: "The column of the identifier of the scheme."},
		"ingest.IdentityMap.components":    {Describe: "The properties that make the key together, for a key that is not an identifier scheme."},
		"ingest.IdentityMap.priority":      {Describe: "The key with the lowest number is tried first.", Min: num(0), Default: 0},
		"ingest.KeyComponent.property":     {Describe: "The property of the type that is a part of the key."},
		"ingest.KeyComponent.column":       {Describe: "The column that gives the value of the property."},
		"ingest.KeyComponent.context":      {Describe: "The link type that leads to the parent object the key is unique inside; it goes with parent."},
		"ingest.KeyComponent.parent":       {Describe: "Which parent object the context means."},
		"ingest.ContextParent.object_type": {Describe: "The object type of the parent."},
		"ingest.ContextParent.identity":    {Describe: "The identity key of the parent, as the columns of the child's row give it."},
		"ingest.IdentifierMap.scheme":      {Describe: "The identifier scheme (GET /v1/identifier-schemes)."},
		"ingest.IdentifierMap.column":      {Describe: "The column of the identifier."},
		"ingest.Feed.identifiers":          {Describe: "Identifiers of schemes that are not keys of the object type."},
		"ingest.Feed.creates_objects":      {Describe: "Whether the feed makes an object exist (a feed that does not only attaches its values to the objects other feeds made).", Default: false},
		"ingest.Feed.retires_objects":      {Describe: "Whether an object the feed made is retired when its row is gone.", Default: false},
		"ingest.Feed.basis":                {Describe: "How the values of the feed are known.", Enum: ingest.BasisNames()},
		"ingest.Feed.approximate":          {Describe: "Whether the values are approximate.", Default: false},
		"ingest.LinkDef.id":                {Describe: "The id of the link definition. " + idForm},
		"ingest.LinkDef.link_type":         {Describe: "The id of the link type of the model (GET /v1/link-types)."},
		"ingest.LinkEnd.feed":              {Describe: "The id of the feed whose rows this end reads."},
		"ingest.LinkEnd.columns":           {Describe: "The columns whose tidied values make the key the condition compares."},
		"ingest.LinkDef.from":              {Describe: "The end the link goes from."},
		"ingest.LinkDef.to":                {Describe: "The end the link goes to."},
		"ingest.LinkDef.condition":         {Describe: "How the other end of a link is found.", Enum: ingest.LinkConditions()},
		"ingest.LinkDef.key_type":          {Describe: "The value type of the model that tidies the key; empty means the text with its ends trimmed."},
		"ingest.LinkDef.basis":             {Describe: "How the links are known.", Enum: ingest.BasisNames()},
		"ingest.LinkDef.attributes":        {Describe: "The attributes of the link type, from a column of the row of the From feed or a fixed value."},
		"ingest.LinkDef.target":            {Describe: "in_list: the key of the row of the To feed the link goes to."},
		"ingest.LinkDef.values":            {Describe: "in_list: the keys of the From feed that make a link."},
		"ingest.LinkDef.range":             {Describe: "in_range: how the To rows give their range.", Enum: ingest.RangeKinds()},
		"ingest.LinkDef.via":               {Describe: "follow_link: the id of the same_key link definition that is followed."},
		"ingest.LinkAttrMap.attribute":     {Describe: "The name of the attribute of the link type."},
		"ingest.LinkAttrMap.column":        {Describe: "The column of the From feed's row that gives the value; with value, not both."},
		"ingest.LinkAttrMap.value":         {Describe: "A fixed value the same for every link of the definition."},
		"ingest.ExpectObjects.object_type": {Describe: "The id of the object type."},
		"ingest.ExpectObjects.count":       {Describe: "How many distinct objects exactly."},
		"ingest.ExpectObjects.min":         {Describe: "How many distinct objects at least, when count is left out."},
		"ingest.ExpectLinks.link_type":     {Describe: "The id of the link type."},
		"ingest.ExpectLinks.matched":       {Describe: "How many link ends found their other end."},
		"ingest.ExpectAbsent.object_type":  {Describe: "An object type of which no object may come out."},
		"ingest.ExpectAbsent.link_type":    {Describe: "A link type of which no matched link may come out."},
		"ingest.ExpectAbsent.problem":      {Describe: "A kind of problem the rows must not give."},
		"ingest.SampleTest.expect":         {Describe: "What the rows are expected to make."},
		"ingest.SampleTest.mode":           {Enum: ingest.SampleModes(), Default: ingest.SampleModeContains},
	}
}

func expectationKindIDs() []string {
	var out []string
	for _, e := range ingest.ExpectationKinds() {
		out = append(out, e.ID)
	}
	return out
}
