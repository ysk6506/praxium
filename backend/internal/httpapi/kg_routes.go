package httpapi

// kgRoutes are the routes that read a KG (rest-api-resources-graph.md 1-1): the KGs themselves, the object of an id with its links (GET), the search of objects
// (a POST that is safe, because its input is too big for an address, ADR-0253), the batch read, the reachable set, and the acceptance that takes a KG back to
// the definitions the server holds (ADR-0164). Each job has one route.
func kgRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/kgs", reader, (*call).kgList),
		get("/v1/kgs/{kg}", reader, (*call).kgOne),
		post("/v1/kgs/{kg}/objects:search", reader, budgeted((*call).objectsSearch)),
		get("/v1/kgs/{kg}/objects/{object_id}", reader, budgeted((*call).objectGet)),
		get("/v1/kgs/{kg}/objects/{object_id}/links", reader, budgeted((*call).objectLinks)),
		post("/v1/kgs/{kg}/objects:batch-get", reader, budgeted((*call).batchGet)),
		post("/v1/kgs/{kg}/queries:reach", reader, budgeted((*call).askReach)),
		get("/v1/kgs/{kg}/schema", reader, (*call).schemaRead),
		post("/v1/kgs/{kg}/value-checks", reader, budgeted((*call).checkValues)),
		post("/v1/kgs/{kg}/definitions:accept", operators, (*call).acceptDefinitions),
	}
}
