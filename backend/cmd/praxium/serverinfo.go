package main

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// serverInfoDesk answers GET /v1/server-info (ADR-0214): the numbers of the build, and for a PostgreSQL store the numbers the database says it has.
type serverInfoDesk struct {
	store string
	// db reads the numbers of the database; nil for a store that has none.
	db interface {
		Numbers(context.Context) (pgstore.Numbers, error)
	}
	// retention reads what the retention of the history did (ADR-0240); nil for a store that deletes none.
	retention func(context.Context) (*httpapi.Retention, error)
}

// serverInfoFor makes the desk of a server over its store.
func serverInfoFor(kind string, store any) serverInfoDesk {
	d := serverInfoDesk{store: kind}
	if db, ok := store.(interface {
		Numbers(context.Context) (pgstore.Numbers, error)
	}); ok {
		d.db = db
	}
	return d
}

// keepingHistory makes the desk say what the retention of the history did (ADR-0240) when the store can tell.
func (d serverInfoDesk) keepingHistory(store any, history historyOptions) serverInfoDesk {
	d.retention = retentionOf(store, history)
	return d
}

// buildNumbers are the numbers of the build that the report of compatibility and the server say: they do not decide whether a build can be taken back
// (buildFormats do) but they decide what the first start and the first run after an upgrade do.
func buildNumbers() map[string]int {
	migrations, _ := pgconn.MigrationsInBuild()
	return map[string]int{"computation_rules": ingest.ComputationRules, "migrations": migrations}
}

// Numbers implements httpapi.ServerInfo.
func (d serverInfoDesk) Numbers(ctx context.Context) (httpapi.ServerNumbers, error) {
	built := buildNumbers()
	out := httpapi.ServerNumbers{
		Store:            d.store,
		Migrations:       httpapi.NumberPair{Build: built["migrations"]},
		StorageFormat:    httpapi.NumberPair{Build: pgconn.StorageFormat},
		ComputationRules: ingest.ComputationRules,
		FalkorSchema:     falkorsink.SchemaVersion,
		Generator:        pgschema.GeneratorVersion,
		KGs:              []httpapi.KGGenerator{},
	}
	rep, err := compatNow()
	if err != nil {
		return httpapi.ServerNumbers{}, err
	}
	out.Compat = httpapi.Compat{Formats: rep.Formats, Numbers: rep.Numbers, StandardModelHash: rep.Standard}
	for _, l := range rep.Releases {
		out.Compat.Releases = append(out.Compat.Releases, httpapi.CompatRelease{Version: l.Version, Back: l.Back, Raised: l.Raised, Changed: l.Changed})
	}
	if d.db == nil {
		return out, nil
	}
	got, err := d.db.Numbers(ctx)
	if err != nil {
		return httpapi.ServerNumbers{}, err
	}
	if d.retention != nil {
		if out.Retention, err = d.retention(ctx); err != nil {
			return httpapi.ServerNumbers{}, err
		}
	}
	out.Migrations.Stored, out.StorageFormat.Stored = &got.MigrationsApplied, &got.StorageFormat
	for _, k := range got.KGs {
		out.KGs = append(out.KGs, httpapi.KGGenerator{KG: k.KG.String(), Name: k.Name, Generator: k.Generator, State: k.State, LegacyHashKey: k.LegacyHashKey})
	}
	return out, nil
}
