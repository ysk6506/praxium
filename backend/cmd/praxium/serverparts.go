package main

import (
	"context"
	"log/slog"

	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// authFor settles who may call the server: the built-in authentication of a production plan, else the development
// authenticator (nil: only the open routes answer).
func authFor(ctx context.Context, p serverPlan, d wiring, store graph.Store, log *slog.Logger) (authKit, error) {
	var kit authKit
	if p.auth != nil {
		var err error
		if kit, err = p.auth(ctx, store, log); err != nil {
			return kit, err
		}
	} else {
		kit = authKit{authn: p.authn, name: "none", close: func() error { return nil }}
		if p.authn != nil {
			kit.name = "development"
		}
	}
	if kit.audit == nil {
		kit.audit = auditLogFor(store, d, log)
	}
	return kit, nil
}

// closeLogged closes the store; the file store takes its last snapshot here, so a failure is worth a line.
func closeLogged(closeStore func() error, log *slog.Logger) {
	if err := closeStore(); err != nil {
		log.Error("praxium store did not close cleanly", slog.String("error", err.Error()))
	}
}

// loadFor runs the plan's load and says what it loaded.
func loadFor(ctx context.Context, p serverPlan, store graph.Store, reg *model.Registry, log *slog.Logger) (*devload.Report, error) {
	if p.load == nil {
		return nil, nil
	}
	rep, err := p.load(ctx, store, reg)
	if rep != nil {
		log.Info("praxium dev truth loaded", slog.Int64("objects", rep.Objects), slog.Int64("links", rep.Links), slog.String("version", rep.VersionID))
	}
	return rep, err
}
