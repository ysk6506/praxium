package pgingest

// What this package keeps unexported and the tests of its units in other packages read (ADR-0226). The tests of the steps of
// the flow live in pgingestmake, pgingestrun and pgingestmeasure so that each package has its own time limit; a package of
// another folder reaches only what is exported, so the few names such a test reads are given here, under the same name with a
// capital letter. Nothing in the code that runs uses them.

// The SQL of the computation of the links and the rules of the expansion that the tests run as they are.
const (
	RclWhoOrder   = rclWhoOrder
	RclWhoSources = rclWhoSources

	RuleClaim     = ruleClaim
	RuleKeyNew    = ruleKeyNew
	RuleKeyOld    = ruleKeyOld
	RuleLimitIn   = ruleLimitIn
	RuleLimitOut  = ruleLimitOut
	RuleOld       = ruleOld
	RuleRetireIn  = ruleRetireIn
	RuleRetireOut = ruleRetireOut

	XkIdent      = xkIdent
	PhaseRebuild = phaseRebuild
	DiffPartKeys = diffPartKeys
	CatalogTable = catalogTable
	CatalogKGID  = catalogKGID
	CatalogKGNo  = catalogKGNo
)

var (
	RclConflictsSQL = rclConflictsSQL
	RclHoldersSQL   = rclHoldersSQL
	RclRegistrySQL  = rclRegistrySQL
	RclFirst        = rclFirst
	ExpRules        = expRules
	FixMarks        = fixMarks
	MarksOf         = marksOf
	StateOf         = stateOf
	AttachRead      = attachRead
	ParseTextArray  = parseTextArray
	TextArray       = textArray
)

// RawDiffKey is a place in the order of the raw comparison: a dataset and a key of it.
type RawDiffKey = rawDiffKey
