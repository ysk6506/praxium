// Package pgalert keeps the state of core.alert on PostgreSQL (ADR-0216, the alerts migration of adapter.pgconn): the cursor over the transitions of the health,
// the issues with their occurrences and what is under them, the silences, what is handed over to the routes, and the heartbeats. It implements core.alert's
// Store and nothing else. Every read goes to the server that takes the writes, because the alerts decide by what they wrote a moment ago.
package pgalert
