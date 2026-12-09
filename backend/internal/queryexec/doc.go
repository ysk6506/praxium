// Package queryexec is the executor of the queries that people write (query-execution.md 2, ADR-0080): the one place that runs the SQL
// of a free-form query, a saved query or a built-in read against the query schema of a KG, and the one that holds the defences.
//
// A query goes through these steps: the caller and the path are checked, the switch that an operator turns to stop a query is looked
// at, the text is screened (screen.go), a place in the pool of the path is taken without waiting (a full pool is an answer, "busy"), a
// read-only repeatable-read transaction is opened, the head of the KG is read as its first statement (it says which set of the query
// schema is the current one, REQ-627), the transaction takes the role of the grade of the caller (SET LOCAL ROLE) and its search path,
// the query is run wrapped in SELECT * FROM (...) q LIMIT n, the rows are read to the limits of rows and bytes, and the transaction
// is rolled back. A free-form query's connection is closed afterwards. Every call, refused or run, is written to the audit.
//
// The defence that holds is the database's: the role has the right to read the query schemas of its grade and nothing else, the
// transaction cannot write, and the functions that can do harm have no right to run (Harden). The screen is the second defence.
package queryexec
