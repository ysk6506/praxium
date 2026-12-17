package main

import (
	"bytes"
	"context"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The connections a person asks for (REQ-486, REQ-491): the check and the introspection of a source. A source is read as a run reads it
// (the same readers, the same egress policy, the same opening of the secrets), but for the one thing asked and under a time limit. The
// definition is the stored one, or a document that is not stored (a screen that is editing a source), which is read and judged as an
// item of the store is before anything connects. What a reader says is its own words, cut so that they hold no value of a secret.

// sourceOpTimeout is how long a check or an introspection may take (REQ-483).
const sourceOpTimeout = 60 * time.Second

// maxOpDatasets is the most datasets one call reads: each is a connection of its own.
const maxOpDatasets = 20

// sourceOps is the service of the routes of the check and the introspection (httpapi.SourceOps).
type sourceOps struct {
	kit  *sourceKit
	desk *itemsDesk
}

var _ httpapi.SourceOps = (*sourceOps)(nil)

func newSourceOps(kit *sourceKit, desk *itemsDesk) *sourceOps {
	return &sourceOps{kit: kit, desk: desk}
}

// definition is the source the call is about: the stored one by its id, or the document read and checked as an item is.
func (o *sourceOps) definition(ctx context.Context, in httpapi.SourceOpInput) (ingest.Source, bool, error) {
	if len(in.Document) > 0 {
		if err := ingest.SecretValues(ingest.ItemKindSource, in.Document); err != nil {
			return ingest.Source{}, false, invalidSource(err)
		}
		src, err := ingest.ParseAdapterSource(bytes.NewReader(in.Document))
		if err != nil {
			if _, ok := ingest.DefinitionErrorsOf(err); !ok {
				return ingest.Source{}, false, &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: -1, Pointer: "/source", Code: "invalid_input.field_format",
					Params: map[string]any{"expected": "a source definition"}, Message: errText(err)}}}
			}
			return ingest.Source{}, false, invalidSource(err)
		}
		return src, false, nil
	}
	_, items, err := o.desk.head(ctx)
	if err != nil {
		return ingest.Source{}, false, err
	}
	for _, it := range items {
		if it.Kind != ingest.ItemKindSource {
			continue
		}
		if src, err := ingest.ParseAdapterSource(bytes.NewReader(it.Body)); err == nil && src.ID == in.SourceID {
			return src, true, nil
		}
	}
	return ingest.Source{}, false, kernel.Errorf(kernel.CodeNotFound, "no source %s", in.SourceID)
}

// invalidSource tells the errors of a document at their place in the body of the request.
func invalidSource(err error) error {
	de, ok := ingest.DefinitionErrorsOf(err)
	if !ok {
		return err
	}
	out := &httpapi.ItemsInvalid{Omitted: de.Omitted}
	for _, e := range de.List {
		out.Problems = append(out.Problems, httpapi.ItemProblem{Item: -1, Document: e.Document, Pointer: "/source" + e.Pointer, Code: e.Code, Params: e.Params, Message: e.Message})
	}
	return out
}

// targetOf is where the source is reached, for the audit line: the host and the port the address of the definition names.
func targetOf(src ingest.Source, stored bool) httpapi.SourceTarget {
	t := httpapi.SourceTarget{SourceID: src.ID, Adapter: src.Adapter, Stored: stored}
	c := src.Connection
	if c == nil {
		return t
	}
	switch src.Adapter {
	case ingest.AdapterPostgres:
		t.Host, t.Port = c.Host, c.Port
		if t.Port == 0 {
			t.Port = 5432
		}
	case ingest.AdapterHTTP:
		if u, err := url.Parse(c.BaseURL); err == nil {
			t.Host = u.Hostname()
			if p, err := strconv.Atoi(u.Port()); err == nil {
				t.Port = p
			} else if u.Scheme == "http" {
				t.Port = 80
			} else {
				t.Port = 443
			}
		}
	}
	return t
}

// session is what one call reads a source with: its reader and what to let go of.
type opSession struct {
	reader ingest.PageReader
	close  func()
}

// open makes the reader of the source for the call, on the egress policy and the secrets of a run.
func (o *sourceOps) open(ctx context.Context, actor string, src ingest.Source) (*opSession, error) {
	r, err := o.kit.forPerson(ctx, actor)
	if err != nil {
		return nil, err
	}
	rd, err := r.newReader(src)
	if err != nil {
		_ = r.secrets.Close()
		return nil, configFailure(err)
	}
	return &opSession{reader: rd, close: func() { _ = r.secrets.Close() }}, nil
}

// chosen are the datasets a call reads: the one named, or each that gives rows of its own (a helper that only gives values to another is
// read through it).
func chosen(src ingest.Source, id string) ([]ingest.Dataset, error) {
	var out []ingest.Dataset
	for _, ds := range src.Datasets {
		switch {
		case id != "" && ds.ID == id:
			return []ingest.Dataset{ds}, nil
		case id == "" && (ds.Collect == nil || *ds.Collect):
			out = append(out, ds)
		}
	}
	if id != "" {
		return nil, &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: -1, Pointer: "/dataset_id", Code: "invalid_input.field_format",
			Params: map[string]any{"expected": "the id of a dataset of the source"}, Message: "the source has no dataset " + id}}}
	}
	if len(out) > maxOpDatasets {
		out = out[:maxOpDatasets]
	}
	return out, nil
}

// Check implements httpapi.SourceOps.
func (o *sourceOps) Check(ctx context.Context, in httpapi.SourceOpInput) (httpapi.SourceCheck, error) {
	src, stored, err := o.definition(ctx, in)
	if err != nil {
		return httpapi.SourceCheck{}, err
	}
	sets, err := chosen(src, in.DatasetID)
	if err != nil {
		return httpapi.SourceCheck{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, sourceOpTimeout)
	defer cancel()
	ses, err := o.open(ctx, in.Actor, src)
	if err != nil {
		return httpapi.SourceCheck{}, err
	}
	defer ses.close()
	out := httpapi.SourceCheck{Target: targetOf(src, stored)}
	for _, ds := range sets {
		out.Datasets = append(out.Datasets, httpapi.DatasetCheck{Dataset: ds.ID, Result: ses.reader.Check(ctx, src.ID, ds)})
	}
	return out, nil
}

// Introspect implements httpapi.SourceOps: the columns and a masked sample of each dataset, read-only.
func (o *sourceOps) Introspect(ctx context.Context, in httpapi.SourceOpInput) (httpapi.SourceIntrospection, error) {
	src, stored, err := o.definition(ctx, in)
	if err != nil {
		return httpapi.SourceIntrospection{}, err
	}
	sets, err := chosen(src, in.DatasetID)
	if err != nil {
		return httpapi.SourceIntrospection{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, sourceOpTimeout)
	defer cancel()
	ses, err := o.open(ctx, in.Actor, src)
	if err != nil {
		return httpapi.SourceIntrospection{}, err
	}
	defer ses.close()
	out := httpapi.SourceIntrospection{Target: targetOf(src, stored)}
	pv, canSample := ses.reader.(ingest.Previewer)
	for _, ds := range sets {
		s := httpapi.DatasetSample{Dataset: ds.ID, Capabilities: ingestsvc.SourceDatasetCapabilities(src, ds), Kind: ingest.CheckOK}
		if !canSample {
			s.Kind, s.Message = ingest.CheckConfig, "the adapter of this source gives no sample"
		} else {
			o.sample(ctx, pv, src.ID, ds, in.MaxRows, &s)
		}
		out.Datasets = append(out.Datasets, s)
	}
	if st, ok := ses.reader.(ingest.Structurer); ok {
		out.Tables = o.structure(ctx, st, src.ID)
	}
	return out, nil
}

// sample reads the first rows of one dataset into its answer. A dataset that cannot be read says why in the words of the reader.
func (o *sourceOps) sample(ctx context.Context, pv ingest.Previewer, source string, ds ingest.Dataset, maxRows int, s *httpapi.DatasetSample) {
	pre, err := pv.Preview(ctx, source, ds, ingest.PreviewOptions{MaxRows: maxRows, MaxPages: 1})
	if err != nil {
		s.Kind, s.Message = ingest.ClassifyCheckError(err), "the dataset could not be read"
		if se, ok := ingest.SourceErrorOf(err); ok {
			s.Message = se.Message
		}
		return
	}
	s.Masked, s.Note = pre.Masked, pre.Note
	for _, p := range pre.Pages {
		for _, r := range p.Rows {
			s.Rows = append(s.Rows, r.Fields)
		}
	}
	for _, c := range ds.Columns {
		s.Columns = append(s.Columns, c.Name)
	}
	if len(s.Columns) == 0 && len(s.Rows) > 0 {
		for k := range s.Rows[0] {
			s.Columns = append(s.Columns, k)
		}
		sort.Strings(s.Columns)
	}
	// the values of the columns the definition does not declare open are left out of what a person reads (ADR-0213); the statistics are of the columns shown
	if ingest.MaskDeclared(ds, s.Rows) {
		s.Masked = true
	}
	var shown []string
	for _, c := range s.Columns {
		if ds.ColumnShown(c) {
			shown = append(shown, c)
		}
	}
	s.Stats = ingest.SampleStats(shown, s.Rows)
	s.KeyCandidates = ingest.KeyCandidates(s.Stats)
}

// structure is what a database offers, or nothing when it cannot be asked (the sample is the answer then).
func (o *sourceOps) structure(ctx context.Context, st ingest.Structurer, source string) []httpapi.DatabaseTable {
	tables, err := st.Structure(ctx, source, ingest.StructureOptions{})
	if err != nil {
		return nil
	}
	out := make([]httpapi.DatabaseTable, 0, len(tables))
	for _, t := range tables {
		dt := httpapi.DatabaseTable{Schema: t.Schema, Name: t.Name, PrimaryKey: t.PrimaryKey}
		for _, c := range t.Columns {
			dt.Columns = append(dt.Columns, httpapi.DatabaseColumn{Name: c.Name, Type: c.Type, Nullable: c.Nullable})
		}
		out = append(out, dt)
	}
	return out
}

// wireItems gives the server the routes that read and change the definitions of the sources (REQ-496) and, when the sources are read, the
// ones that reach them for a person: the check, the introspection and the secrets (REQ-491, REQ-475).
func wireItems(cfg *httpapi.Config, dir string, d wiring, f *following, sources *sourceKit, on servedStore) {
	desk := newItemsDesk(dir, d, f)
	cfg.DefinitionItems = desk
	if sources != nil {
		ops := newSourceOps(sources, desk)
		cfg.SourceOps = ops
		if up := newUploadDesk(ops, sources.inbox); up != nil {
			cfg.Uploads = up
		}
		cfg.Secrets = newSecretDesk(d, sources.loc, desk)
		cfg.WebhookKeys = newHookDesk(d, sources.hookLoc, desk)
		if td := newTrialDesk(on.trials, trialParts{items: desk, ops: ops, kgs: on.store, events: on.events, clock: d.clock, log: on.log, hold: on.holdFunc(), dups: on.dups, tmpDir: d.tmpDir}); td != nil {
			cfg.TrialIngests = td
		}
	}
}
