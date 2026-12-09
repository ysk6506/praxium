package ingest

import "io"

// The operations of a refinement that this build has. The design's fourteen are a closed list (pipeline.md 2.2; ADR-0008
// decision 9). The first nine read one row and give one row, so they need no state between rows. The other five (expand_rows,
// pivot, join, union and dedupe) change the number of rows or read two inputs: a refinement that begins with one of them is a
// derived dataset (derived.go, ADR-0196).
const (
	OpFilter        = "filter"
	OpFillEmpty     = "fill_empty"
	OpReplace       = "replace"
	OpSplitColumn   = "split_column"
	OpSelectRename  = "select_rename"
	OpCast          = "cast"
	OpRegexExtract  = "regex_extract"
	OpConcat        = "concat"
	OpLookupReplace = "lookup_replace"
	OpExpandRows    = "expand_rows"
	OpPivot         = "pivot"
	OpJoin          = "join"
	OpUnion         = "union"
	OpDedupe        = "dedupe"
)

// SupportedOps are the operations this build has, in the order the guide lists them.
var SupportedOps = []string{OpFilter, OpFillEmpty, OpReplace, OpSplitColumn, OpSelectRename, OpCast, OpRegexExtract, OpConcat, OpLookupReplace,
	OpExpandRows, OpPivot, OpJoin, OpUnion, OpDedupe}

// The pure functions of the replace operation (a closed list; pipeline.md 2.2).
const (
	FuncTrim  = "trim"
	FuncLower = "lower"
	FuncUpper = "upper"
	FuncMap   = "map"
)

// Op is one operation of a refinement. A filter keeps the rows that pass every test it has; a fill gives an empty
// cell a value; a replace rewrites the cells of a column with a function of the closed list. The others make or
// change columns (see refine_ops.go): split_column cuts a cell at a separator into new columns, select_rename keeps and
// renames columns, cast writes a cell as the tidy text of a value type, regex_extract takes the groups of a pattern
// into new columns, concat joins columns into a new one and lookup_replace looks a cell up in a table of the mapping.
type Op struct {
	Op       string            `json:"op"`
	Column   string            `json:"column,omitempty"`
	In       []string          `json:"in,omitempty"`
	NotIn    []string          `json:"not_in,omitempty"`
	NotEmpty bool              `json:"not_empty,omitempty"`
	Value    string            `json:"value,omitempty"`
	Func     string            `json:"function,omitempty"`
	Map      map[string]string `json:"map,omitempty"`
	// Separator cuts (split_column) or joins (concat).
	Separator string `json:"separator,omitempty"`
	// Into names the columns the operation makes: two or more for split_column, one per group for regex_extract, one for concat and
	// at most one for lookup_replace (none: the cell is changed where it is).
	Into []string `json:"into,omitempty"`
	// Columns are the columns concat joins, or the columns select_rename keeps (none: all of them).
	Columns []string `json:"columns,omitempty"`
	// Rename maps the old name of a column to its new one (select_rename).
	Rename map[string]string `json:"rename,omitempty"`
	// Pattern is the regular expression of regex_extract (RE2: it takes time in proportion to the cell).
	Pattern string `json:"pattern,omitempty"`
	// To is the value type cast writes: integer, number, boolean, time, ipv4_address, mac_address, serial_number or fqdn.
	To string `json:"to,omitempty"`
	// Table is what lookup_replace looks a cell up in, by the cell as it is; Default is what a cell it does not have becomes (none: the cell stays).
	Table   map[string]string `json:"table,omitempty"`
	Default *string           `json:"default,omitempty"`
	// The fields of the operations that make a derived dataset (derived.go). With is the second input of join, Inputs the inputs union
	// puts after the refinement's own, On the pairs of columns join matches, Kind inner or left, GroupBy, PivotColumn, ValueColumn and
	// Values what pivot gathers, OrderBy and Keep what dedupe keeps (Columns says which rows are the same).
	With        string   `json:"with,omitempty"`
	Inputs      []string `json:"inputs,omitempty"`
	On          []JoinOn `json:"on,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	GroupBy     []string `json:"group_by,omitempty"`
	PivotColumn string   `json:"pivot_column,omitempty"`
	ValueColumn string   `json:"value_column,omitempty"`
	PivotValues []string `json:"pivot_values,omitempty"`
	OrderBy     string   `json:"order_by,omitempty"`
	Keep        string   `json:"keep,omitempty"`
}

// JoinOn is one pair of columns a join matches: the column of the left input and the column of the right one.
type JoinOn struct {
	Left  string `json:"left"`
	Right string `json:"right"`
}

// Refinement is a refined dataset: the rows of an input dataset (or of an earlier refinement) after the
// operations, in order. Rows keep their natural key.
type Refinement struct {
	ID    string `json:"id"`
	Input string `json:"input"`
	Ops   []Op   `json:"ops"`
}

// AttrMap maps one column to one attribute of the object type. Rank says which feed wins when two give a
// value: the lower is first (pipeline.md 3.2).
type AttrMap struct {
	Attribute string `json:"attribute"`
	Column    string `json:"column"`
	Rank      int    `json:"rank,omitempty"`
	// LowerSensitivity is the reason to let the attribute be less sensitive than the column it reads (ADR-0008, REQ-173). It
	// has to be asked for: a change of the definitions that has it is approved by the admin alone (definitions.Belonging).
	LowerSensitivity string `json:"lower_sensitivity,omitempty"`
}

// KeyComponent maps a column to one property that is a component of an identity key. A component that is a
// context instead names the link type that leads to the parent object the key is unique inside, and says which
// parent that is (Context and Parent, without Property and Column; ADR-0086). Only the new ingestion flow reads a
// context component: the first one of its key, at most one in a key.
type KeyComponent struct {
	Property string         `json:"property,omitempty"`
	Column   string         `json:"column,omitempty"`
	Context  string         `json:"context,omitempty"`
	Parent   *ContextParent `json:"parent,omitempty"`
}

// ContextParent says which object a context component points at: its object type and the identity key of the parent
// as the columns of the child's row give it. The identity may itself begin with a context component, which names the
// parent's own parent, up to the depth a mapping may nest.
type ContextParent struct {
	ObjectType string      `json:"object_type"`
	Identity   IdentityMap `json:"identity"`
}

// IdentityMap maps columns to one identity key of the standard model: a scheme with the column of its identifier,
// or the properties of a key made of properties. Priority orders the keys of a feed: the lowest is tried first.
type IdentityMap struct {
	KeyName    string         `json:"key_name,omitempty"`
	Scheme     string         `json:"scheme,omitempty"`
	Column     string         `json:"column,omitempty"`
	Components []KeyComponent `json:"components,omitempty"`
	Priority   int            `json:"priority,omitempty"`
}

// IdentifierMap gives an object an identifier of a scheme that is not one of its keys.
type IdentifierMap struct {
	Scheme string `json:"scheme"`
	Column string `json:"column"`
}

// Feed maps a dataset to one object type (pipeline.md 3.1). A feed that creates objects is the one that makes an
// object exist; one that does not only attaches its values to the objects other feeds made.
type Feed struct {
	ID             string          `json:"id"`
	Dataset        string          `json:"dataset"`
	ObjectType     string          `json:"object_type"`
	Attributes     []AttrMap       `json:"attributes"`
	Identity       []IdentityMap   `json:"identity"`
	Identifiers    []IdentifierMap `json:"identifiers,omitempty"`
	CreatesObjects bool            `json:"creates_objects,omitempty"`
	RetiresObjects bool            `json:"retires_objects,omitempty"`
	Basis          string          `json:"basis"`
	Approximate    bool            `json:"approximate,omitempty"`
	// Expectations are what the receiving judges the rows this feed reads by (REQ-170); a violation warns or fails the run.
	Expectations []Expectation `json:"expectations,omitempty"`
}

// LinkEnd says which rows of which feed one end of a link definition reads: the feed and the columns whose
// tidied values make the key the condition compares.
type LinkEnd struct {
	Feed    string   `json:"feed"`
	Columns []string `json:"columns"`
}

// The conditions of a link definition; the design lists six (pipeline.md 5.2). The first three find the other end of a link by one
// key a row gives for its side, a lookup in the index of the To side. The other three (in_range: an address in a range, same_parent:
// the parts of one parent, follow_link: the end of another link) are not a lookup by one key: the compilation turns each into a
// derived dataset of the pairs it finds and a same_key link over it (lkcond.go, ADR-0196).
const (
	ConditionSameKey     = "same_key"
	ConditionSlotMatches = "slot_matches"
	ConditionInList      = "in_list"
	ConditionInRange     = "in_range"
	ConditionSameParent  = "same_parent"
	ConditionFollowLink  = "follow_link"
)

// SupportedConditions are the link conditions this build has.
var SupportedConditions = []string{ConditionSameKey, ConditionSlotMatches, ConditionInList, ConditionInRange, ConditionSameParent, ConditionFollowLink}

// LinkAttrMap gives one attribute of the link type a value: the cell of a column of the From feed's row, or a fixed
// value the same for every link of the definition. It is one of the two: Column and Value together, or neither, is
// an error when the mapping is compiled (ADR-0066). Value is a pointer so that an empty fixed value is told from none.
type LinkAttrMap struct {
	Attribute string  `json:"attribute"`
	Column    string  `json:"column,omitempty"`
	Value     *string `json:"value,omitempty"`
}

// LinkDef makes the links of one link type from two feeds: a link goes from the object of a row of From to the
// object of the row of To that its condition finds (same_key: the one that has the same key; slot_matches: the same
// container and slot; in_list: the one whose key is Target, for a row whose key is listed). KeyType is the value type that tidies the key (the name of a
// value type of the model); empty means the text with its ends trimmed. Attributes fill the attributes of the link
// type from the row of From (ADR-0066).
type LinkDef struct {
	ID         string        `json:"id"`
	LinkType   string        `json:"link_type"`
	From       LinkEnd       `json:"from"`
	To         LinkEnd       `json:"to"`
	Condition  string        `json:"condition"`
	KeyType    string        `json:"key_type,omitempty"`
	Basis      string        `json:"basis,omitempty"`
	Attributes []LinkAttrMap `json:"attributes,omitempty"`
	// Values and Target are the argument of in_list: a row of the From feed makes a link when its key is one of Values, and
	// the link goes to the object of the row of the To feed whose key is Target. They are for no other condition.
	Values []string `json:"values,omitempty"`
	Target string   `json:"target,omitempty"`
	// Range and Via are the arguments of in_range and follow_link. Range says how the To rows give their range: cidr (one column, 10.1.2.0/24) or
	// span (two columns, the first and the last value). Via is the id of the same_key link definition follow_link follows.
	Range string `json:"range,omitempty"`
	Via   string `json:"via,omitempty"`
}

// Mapping is the whole mapping definition: what the refinements, the feeds and the link definitions are.
type Mapping struct {
	// Version is the version of the document; none is version 1. ID names the mapping and may be left out (ADR-0075).
	Version     *int         `json:"version,omitempty"`
	ID          string       `json:"id,omitempty"`
	Refinements []Refinement `json:"refinements,omitempty"`
	Feeds       []Feed       `json:"feeds"`
	Links       []LinkDef    `json:"links,omitempty"`
	// Tests are the synthetic sample tests of the mapping by name (REQ-171); a merge runs them.
	Tests map[string]SampleTest `json:"tests,omitempty"`
}

// ParseMapping reads a mapping definition. It is checked against the registry when it is compiled.
func ParseMapping(r io.Reader) (Mapping, error) {
	var m Mapping
	if err := decodeStrict(r, DocumentMapping, "mapping definition", &m); err != nil {
		return Mapping{}, err
	}
	return m, nil
}
