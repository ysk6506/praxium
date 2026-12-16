package model

import "github.com/ysk6506/praxium/backend/internal/kernel"

// Kinds of typed ids. An id of one kind cannot be passed where another is expected.
type (
	// ObjectTypeKind marks ObjectTypeID.
	ObjectTypeKind struct{}
	// PropertyKind marks PropertyID.
	PropertyKind struct{}
	// ValueTypeKind marks ValueTypeID.
	ValueTypeKind struct{}
	// IdentifierSchemeKind marks the ids of identifier schemes.
	IdentifierSchemeKind struct{}
	// TraitKind marks TraitID.
	TraitKind struct{}
	// LinkTypeKind marks LinkTypeID.
	LinkTypeKind struct{}
	// BindingKind marks BindingID.
	BindingKind struct{}
	// ActionTypeKind marks ActionTypeID.
	ActionTypeKind struct{}
)

// The ids of definitions. An id never changes, even when the name does
// (REQ-233); every reference between definitions is by id.
type (
	// ObjectTypeID identifies an object type.
	ObjectTypeID = kernel.ID[ObjectTypeKind]
	// PropertyID identifies a property.
	PropertyID = kernel.ID[PropertyKind]
	// ValueTypeID identifies a value type.
	ValueTypeID = kernel.ID[ValueTypeKind]
	// IdentifierSchemeID is the id of an identifier scheme.
	IdentifierSchemeID = kernel.ID[IdentifierSchemeKind]
	// TraitID identifies a trait.
	TraitID = kernel.ID[TraitKind]
	// LinkTypeID identifies a link type.
	LinkTypeID = kernel.ID[LinkTypeKind]
	// BindingID identifies a binding.
	BindingID = kernel.ID[BindingKind]
	// ActionTypeID identifies an action type.
	ActionTypeID = kernel.ID[ActionTypeKind]
)

// Definitions is a set of definitions as written in data files: the input of
// the checks and of NewRegistry. Numbers left at zero are assigned by NewRegistry.
type Definitions struct {
	// ModelVersion is the version of the standard model; it goes up with the product.
	ModelVersion int `json:"model_version"`
	// Reserved lists numbers that were given once and may never be given again.
	Reserved    Reserved           `json:"reserved"`
	ValueTypes  []ValueType        `json:"value_types"`
	Schemes     []IdentifierScheme `json:"identifier_schemes"`
	Traits      []Trait            `json:"traits"`
	ObjectTypes []ObjectType       `json:"object_types"`
	LinkTypes   []LinkType         `json:"link_types"`
	ActionTypes []ActionType       `json:"action_types"`
	// IdentityEquivalence says, per object type, which identity keys name the same thing seen by another source (ADR-0243 decision D).
	// It is a table for the duplicate management and stays out of the hash.
	IdentityEquivalence []IdentityEquivalence `json:"identity_equivalence,omitempty"`
}

// Crosswalk is one line of the table that maps a definition to an item of an external standard (ADR-0243 decision A5). It stays out of the
// hash: changing it changes no definition.
type Crosswalk struct {
	Standard    string `json:"standard"`
	Version     string `json:"version,omitempty"`
	Item        string `json:"item"`
	Relation    string `json:"relation"`
	LicenseNote string `json:"license_note,omitempty"`
}

// The relations of a crosswalk line.
const (
	CrosswalkSame     = "same"
	CrosswalkNarrower = "narrower"
	CrosswalkBroader  = "broader"
	CrosswalkRelated  = "related"
)

// IdentityEquivalence lists, for one object type, the groups of identity keys that may be taken as names of the same thing (a serial
// number and a system UUID of one server), and the values that must never be taken as the same (ADR-0243 decision D).
type IdentityEquivalence struct {
	Type string `json:"type"`
	// Same are groups of key names: an identifier scheme id ("is.wwn") or a property id ("pr.serialized.serial_number") or the pair
	// "pr.serialized.manufacturer+pr.serialized.serial_number".
	Same [][]string `json:"same"`
	// Never are keys that name something else than the object even when they match (a host name that is reused).
	Never []string `json:"never,omitempty"`
	// Evidence are the weak signs that two objects of the type are one although no key is shared (ADR-0242 decision 1.4). They are not in
	// the hash of the model.
	Evidence []IdentityEvidence `json:"evidence,omitempty"`
}

// Reserved are the numbers that stay out of use. A number of a retired
// definition is listed here, so a new definition never gets it.
type Reserved struct {
	TypeNos     []int `json:"type_no"`
	LinkTypeNos []int `json:"link_type_no"`
	AttrNos     []int `json:"attr_no"`
}

// ValueType is a named value type on top of a base kind. Its check and its
// normalisation are code (see Registry.Normalize); the data names the type.
type ValueType struct {
	ID          ValueTypeID `json:"id"`
	Name        string      `json:"name"`
	Base        BaseKind    `json:"base"`
	Description string      `json:"description,omitempty"`
}

// Need is a channel that a trait or a type needs to be served by (kg-model.md 6).
// An empty strength is allowed only for the management channel, whose loss
// leaves the service alive.
type Need struct {
	Channel  Channel  `json:"channel"`
	Strength Strength `json:"strength,omitempty"`
}

// Trait is a property of many types: it gives properties and declares needs.
type Trait struct {
	ID          TraitID    `json:"id"`
	Name        string     `json:"name"`
	Aliases     []string   `json:"aliases,omitempty"`
	Description string     `json:"description,omitempty"`
	Properties  []Property `json:"properties,omitempty"`
	Needs       []Need     `json:"needs,omitempty"`
}

// ObjectNameProperty is the name of the property whose value is the name of an object: the ingestion puts it in the column name of the
// table of the type, besides the document, and the query schema shows that column to every grade (ADR-0113).
const ObjectNameProperty = "name"

// Property is one attribute of an object type, a trait or a link type.
//
// Namespace is empty for a property of its owner's own namespace, which is
// every standard property. An organisation adds properties to standard types
// and traits as overlays (overlay.go); those carry Namespace org, a name that
// begins with "org." and a number from OrgNumberBase up. A standard name has
// no dot, so the two never clash. DisplayNames are labels by language and, like
// Name, stay out of the hash.
type Property struct {
	ID           PropertyID        `json:"id"`
	AttrNo       int               `json:"attr_no,omitempty"`
	Name         string            `json:"name"`
	Namespace    Namespace         `json:"namespace,omitempty"`
	DisplayNames map[string]string `json:"display_names,omitempty"`
	Aliases      []string          `json:"aliases,omitempty"`
	ValueType    ValueTypeID       `json:"value_type"`
	Unit         string            `json:"unit,omitempty"`
	EnumValues   []string          `json:"enum_values,omitempty"`
	Required     bool              `json:"required,omitempty"`
	ChangeClass  ChangeClass       `json:"change_class"`
	Sensitivity  Sensitivity       `json:"sensitivity,omitempty"`
	HistoryKind  HistoryKind       `json:"history_kind,omitempty"`
	// FreshWithin is how old the last observation of a value may be before the value is stale: a duration ("90m", "36h") or a number
	// of days ("7d"). Empty takes the default of the change class (EffectiveFreshness, REQ-108). It is in the hash only when set.
	FreshWithin string `json:"fresh_within,omitempty"`
	ScopeKey    bool   `json:"scope_key,omitempty"`
	// SetsParam is, on the property of a link type, the enum parameter of the link's meaning that the value of the
	// property gives for each link (ADR-0066, REQ-436); empty for a property that sets none.
	SetsParam    string     `json:"sets_param,omitempty"`
	Status       Status     `json:"status,omitempty"`
	SupersededBy PropertyID `json:"superseded_by,omitempty"`
	Description  string     `json:"description,omitempty"`
}

// KeyComponent is one part of an identity key. It is exactly one of three
// kinds. A property of the type, whose value type tidies the value. A
// context, the link type that leads to the object this one is identified
// inside (a port name inside its device, kg-model.md 10.2). A set, a link
// type whose far objects together name this one (a pair of switches names
// their domain): the key uses the sorted internal ids of those objects, so
// the order they arrive in does not matter. A set reads the links that leave
// this object, or with Incoming the links that arrive at it, and may demand an
// exact number of members with Size (0 means any number).
type KeyComponent struct {
	Property PropertyID `json:"property,omitempty"`
	Context  LinkTypeID `json:"context,omitempty"`
	Set      bool       `json:"set,omitempty"`
	Incoming bool       `json:"incoming,omitempty"`
	Size     int        `json:"size,omitempty"`
}

// IdentityKey is one way to recognise an object, in priority order in the
// list of a type. Its components together are unique: within the context
// object when there is one, worldwide for a strong key and only inside a
// border for a weak one. A key may name an identifier scheme, the kind of the
// identifier in the identifier table (kg-model.md 10.1); with no component
// the identifier of that scheme is the whole key.
type IdentityKey struct {
	Components []KeyComponent     `json:"components,omitempty"`
	Strength   IdentityStrength   `json:"strength"`
	Scheme     IdentifierSchemeID `json:"scheme,omitempty"`
}

// IdentifierScheme is a kind of external identifier (a serial number, a
// management system's id) declared once, so that no key names one as free
// text. Its normaliser is the value type that tidies the value (kg-model.md
// 10.2); the border an identifier is valid in is stored on each identifier.
type IdentifierScheme struct {
	ID          IdentifierSchemeID `json:"id"`
	Name        string             `json:"name"`
	Aliases     []string           `json:"aliases,omitempty"`
	Namespace   Namespace          `json:"namespace"`
	Normalizer  ValueTypeID        `json:"normalizer"`
	Description string             `json:"description,omitempty"`
	// Scope is where the identifier is unique: global, source (inside one source system), parent (inside the object it is part of) or
	// host (inside one machine). Empty is global. Reuse says whether a value may be given again to another thing later (unique, or
	// reusable). PlaceholderValues are values a maker leaves in a blank field, which never identify anything. All three go in the hash
	// only when set (ADR-0243 decision D).
	Scope             string   `json:"scope,omitempty"`
	Reuse             string   `json:"reuse,omitempty"`
	PlaceholderValues []string `json:"placeholder_values,omitempty"`
}

// ObjectType is a kind of object (kg-model.md 3.1).
type ObjectType struct {
	ID            ObjectTypeID      `json:"id"`
	TypeNo        int               `json:"type_no,omitempty"`
	Name          string            `json:"name"`
	Aliases       []string          `json:"aliases,omitempty"`
	Namespace     Namespace         `json:"namespace"`
	Layer         Layer             `json:"layer"`
	Tier          Tier              `json:"tier,omitempty"`
	Parent        ObjectTypeID      `json:"parent,omitempty"`
	Traits        []TraitID         `json:"traits,omitempty"`
	Needs         []Need            `json:"needs,omitempty"`
	Properties    []Property        `json:"properties,omitempty"`
	IdentityKeys  []IdentityKey     `json:"identity_keys,omitempty"`
	TitleProperty PropertyID        `json:"title_property,omitempty"`
	DisplayNames  map[string]string `json:"display_names,omitempty"`
	StandardRef   string            `json:"standard_ref,omitempty"`
	Crosswalk     []Crosswalk       `json:"crosswalk,omitempty"`
	// RetentionClass is durable (empty) or ephemeral: an ephemeral object is short-lived and many (a job); it is closed when its end
	// event comes, or when it is no longer seen, and its history is deleted by age (ADR-0243 decision C2). It goes in the hash when set.
	RetentionClass string       `json:"retention_class,omitempty"`
	Description    string       `json:"description,omitempty"`
	Status         Status       `json:"status"`
	SupersededBy   ObjectTypeID `json:"superseded_by,omitempty"`
	Contacts       []string     `json:"contacts,omitempty"`
}

// Endpoint is one end of a binding or one target of an action: a type (with
// its subtypes), a trait, or any object. Ref is the id of the type or trait.
type Endpoint struct {
	Kind EndpointKind `json:"kind"`
	Ref  string       `json:"ref,omitempty"`
}

// Binding is one pair of ends a link type may join (kg-model.md 3.5). The
// parameter constraints narrow what the link type allows: a parameter name and
// the values (or, for failover_to, the object type ids) this binding accepts.
// The parameter defaults say which of the allowed values a link takes when
// nothing says otherwise (ResolveParams gives the order); a default is one of
// the allowed values.
type Binding struct {
	ID               BindingID           `json:"id"`
	From             Endpoint            `json:"from"`
	To               Endpoint            `json:"to"`
	Cardinality      Cardinality         `json:"cardinality"`
	ParamConstraints map[string][]string `json:"param_constraints,omitempty"`
	ParamDefaults    map[string]string   `json:"param_defaults,omitempty"`
	// PointToPoint turns on the meaning of a point-to-point connection for the links of this binding (ADR-0059 decision 5,
	// REQ-424): the two ends need each other. It is a property of the binding, not of the link type, and only a binding
	// that joins a network port to a network port may have it (the check says so).
	PointToPoint bool `json:"point_to_point,omitempty"`
}

// LinkType is a kind of link: one name, one meaning, many bindings.
type LinkType struct {
	ID            LinkTypeID        `json:"id"`
	LinkTypeNo    int               `json:"link_type_no,omitempty"`
	Name          string            `json:"name"`
	Aliases       []string          `json:"aliases,omitempty"`
	Namespace     Namespace         `json:"namespace"`
	Meaning       Meaning           `json:"meaning"`
	MeaningParams map[string]string `json:"meaning_params,omitempty"`
	DelayClass    DelayClass        `json:"delay_class,omitempty"`
	Properties    []Property        `json:"properties,omitempty"`
	Bindings      []Binding         `json:"bindings,omitempty"`
	Crosswalk     []Crosswalk       `json:"crosswalk,omitempty"`
	Description   string            `json:"description,omitempty"`
	Status        Status            `json:"status"`
	SupersededBy  LinkTypeID        `json:"superseded_by,omitempty"`
}

// ActionType is a kind of action with the four risk axes (kg-model.md 3.6, 12).
// Only the list and the meaning exist for now; running an action is a later step.
type ActionType struct {
	ID              ActionTypeID  `json:"id"`
	Name            string        `json:"name"`
	Aliases         []string      `json:"aliases,omitempty"`
	Namespace       Namespace     `json:"namespace"`
	AppliesTo       []Endpoint    `json:"applies_to"`
	Mutates         bool          `json:"mutates"`
	Reversibility   Reversibility `json:"reversibility,omitempty"`
	Disruption      Disruption    `json:"disruption"`
	Physical        bool          `json:"physical"`
	DeclaredEffects []string      `json:"declared_effects,omitempty"`
	Inverse         ActionTypeID  `json:"inverse,omitempty"`
	Description     string        `json:"description,omitempty"`
	Status          Status        `json:"status"`
	SupersededBy    ActionTypeID  `json:"superseded_by,omitempty"`
}

// EffectiveHistory is the history kind a property really has: its own when
// set, else the default of its change class (static and slow are versioned,
// dynamic is volatile).
func (p Property) EffectiveHistory() HistoryKind {
	if p.HistoryKind != "" {
		return p.HistoryKind
	}
	if p.ChangeClass == ChangeDynamic {
		return HistoryVolatile
	}
	return HistoryVersioned
}

// EffectiveSensitivity is the sensitivity of a property; an empty one is open.
func (p Property) EffectiveSensitivity() Sensitivity {
	if p.Sensitivity == "" {
		return SensitivityOpen
	}
	return p.Sensitivity
}

// EffectiveTier is the tier of an object type; an empty one is core.
func (t ObjectType) EffectiveTier() Tier {
	if t.Tier == "" {
		return TierCore
	}
	return t.Tier
}

// EffectiveDelay is the delay class of a link type; an empty one is immediate.
func (l LinkType) EffectiveDelay() DelayClass {
	if l.DelayClass == "" {
		return DelayImmediate
	}
	return l.DelayClass
}
