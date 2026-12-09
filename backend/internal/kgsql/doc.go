// Package kgsql is the reader of the built-in reads of a KG over the query executor (ADR-0198, query-execution.md 4): find, get, neighbors and
// the reachable set. The server makes the statement from the typed input and the model it holds (the names of types and properties are checked
// against the model and quoted, the values are bound and never written into the text), the executor runs it in the role of the grade of the caller,
// and the rows become the answers of core.query. REST and MCP reach it through the one use case, core.kgread, so a question has one reading.
//
// A read is as of the head of the KG, or, when the question pins it (a change number or a sealed version), as of that change number: the executor
// then reads the set of the query schema that shows the KG as of a change number (REQ-129). A question may also say the generation of the KG it
// expects, and another generation is refused (REQ-237).
package kgsql
