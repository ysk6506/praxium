// Package savedquery keeps the saved queries and runs them (saved-queries.md, ADR-0186): SQL a person wrote with named values, saved as a
// definition, prepared by the database when it is saved (the columns it gives, the lowest grade that can call it), checked again when the
// server starts or the model changes, and run for a caller in the role of the caller's grade, never in the role of the person who saved it.
// Every run, every preparation and every plan goes through the query executor (adapter.queryexec); this package makes no query of its own on
// the data.
package savedquery
