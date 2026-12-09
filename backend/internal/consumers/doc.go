// Package consumers answers "who reads what" (ADR-0201): the history of the callers that read the KG, made from the audit record, and what follows from
// it: who is affected when a type or an attribute changes, and which types, attributes and feeds nobody reads.
//
// It reads the record through the port of core.access and keeps nothing of its own: the lines of the reads (mcp_read, rest_read) and of the saved
// queries that were called (query_audit) hold names of the model and never a value, so the history holds none. A window is read page by page, newest
// first, and stops at a number of lines (MaxScan) that it says it stopped at.
package consumers
