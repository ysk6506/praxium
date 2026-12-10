package pgstore

import "github.com/lib/pq"

// What this package keeps unexported and the tests of its units in other packages read (ADR-0226). The tests of the making
// and the adjusting of the schemas of a KG live in pgstoreschema and pgstoremake so that each package has its own time limit;
// a package of another folder reaches only what is exported, so the few names such a test reads are given here, under the same
// name with a capital letter. Nothing in the code that runs uses them.

// The steps of a transaction of a making, an adjustment or a delete that the hooks SchemaSeen and DeleteSeen tell.
const (
	DeleteStepCompute = deleteStepCompute
	DeleteStepLast    = deleteStepLast
	DeleteStepMark    = deleteStepMark
	DeleteStepQuery   = deleteStepQuery
	DeleteStepSource  = deleteStepSource

	SchemaStepAdjust = schemaStepAdjust
	SchemaStepFresh  = schemaStepFresh
	SchemaStepMake   = schemaStepMake
	SchemaStepQuery  = schemaStepQuery

	SchemaLockPrefix = schemaLockPrefix
	QueryMarkPrefix  = queryMarkPrefix
)

var (
	BuildPlan        = buildPlan
	QueryParts       = queryParts
	RunQuerySteps    = runQuerySteps
	DropQuerySchema  = dropQuerySchema
	EnsureQueryRoles = ensureQueryRoles
	ReadInstallToken = readInstallToken
	ReadToken        = readToken
	JoinMaking       = joinMaking
	PartGoesOn       = partGoesOn
	QueryMark        = queryMark
	DocAttrs         = docAttrs
	MakeTestKG       = makeTestKG
	TestKGKey        = testKGKey
	TestKGModels     = testKGModels
)

// SQLState is the SQLSTATE code of an error that the server answered (a *pq.Error that the error is, not one it wraps), and whether it is one.
// The tests of the folders that may not import the driver read the codes of the server with it.
func SQLState(err error) (string, bool) {
	pe, ok := err.(*pq.Error)
	if !ok {
		return "", false
	}
	return string(pe.Code), true
}
