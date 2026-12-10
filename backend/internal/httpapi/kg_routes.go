package httpapi

// kgRoutes are the routes that read a KG (rest-api-resources-graph.md 1-1): the
// KGs themselves, and the first three closed queries in their short GET form
// (find, get and neighbors) in their short GET form and with the whole input in a body, and the acceptance that takes a KG back to the
// definitions the server holds (ADR-0164).
func kgRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/kgs", reader, (*call).kgList),
		get("/v1/kgs/{kg}", reader, (*call).kgOne),
		get("/v1/kgs/{kg}/objects", reader, budgeted((*call).objectsFind)),
		get("/v1/kgs/{kg}/objects/{object_id}", reader, budgeted((*call).objectGet)),
		get("/v1/kgs/{kg}/objects/{object_id}/links", reader, budgeted((*call).objectLinks)),
		post("/v1/kgs/{kg}/queries:find", reader, budgeted((*call).askFind)),
		post("/v1/kgs/{kg}/queries:get", reader, budgeted((*call).askGet)),
		post("/v1/kgs/{kg}/objects:batch-get", reader, budgeted((*call).batchGet)),
		post("/v1/kgs/{kg}/queries:neighbors", reader, budgeted((*call).askNeighbors)),
		post("/v1/kgs/{kg}/queries:reach", reader, budgeted((*call).askReach)),
		get("/v1/kgs/{kg}/schema", reader, (*call).schemaRead),
		post("/v1/kgs/{kg}/value-checks", reader, budgeted((*call).checkValues)),
		post("/v1/kgs/{kg}/definitions:accept", operators, (*call).acceptDefinitions),
	}
}
