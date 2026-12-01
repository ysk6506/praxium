// Package ingestsvc is the service of the runs of the sources (ADR-0134): it starts a run of a source of a KG, reads the runs, asks a
// run to cancel, takes over the runs a server left when it starts, and leaves the runs where they are when the server goes down. It
// drives each run with the runner of the new flow (core.ingest's Flow, ADR-0129) on a goroutine of its own, at most MaxRunning at once
// in a server, and tells the runner of a cancel that any server asked for. It knows no database, no file and no network: the record of
// runs, the store of the KGs and what one run reads by (the plans, the model and the readers of the sources) come in through its ports,
// and the composition root gives the adapters. The REST routes (adapter.http) need this unit alone.
package ingestsvc
