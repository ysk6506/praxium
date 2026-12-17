package ingestsvc

import (
	"context"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What the service gives a reader of the sources (ADR-0135): the sources of the definitions that have a mapping (the ones a run can be
// started for), by what their definition says of them and the run each had last. A reader is never given what a source is reached by (its
// address, its database, the names of its secrets) or a value of it: the summary names the source, its adapter and its datasets, and
// that is all.

// SourceInfo is a source of the definitions as a reader sees it. LastRun is nil when the source has had no run in any KG.
type SourceInfo struct {
	ID        string
	Name      string
	Adapter   string
	Collector string
	Disabled  bool
	Datasets  []SourceDataset
	// Revision is the revision of the definition (ingest.SourceRevisionOf): what a run is pinned to, so a person sees whether a run read this definition.
	Revision string
	LastRun  *RunRef
	// Windows are the times of day (UTC) the source may be read; none is any time.
	Windows []ingest.Window
	// BreakerUntil is when a source that failed again and again is let through again; zero when it is not cut off.
	BreakerUntil time.Time
	// Connection is how the last check of the connection came out; nil when there was none yet.
	Connection *ConnectionState
	// Schedule is how often the server runs the source by itself; nil for a source with no schedule.
	Schedule *SourceSchedule
	// Kafka is the consumer of a source of the kafka adapter (ADR-0231); nil for the others.
	Kafka *ingest.KafkaStatus
	// Signal is what the source says of its signals (ADR-0256 decision 3); nil for a source that has no webhook of the kind signal.
	Signal *SourceSignal
}

// SourceSchedule is the schedule of a source as a reader sees it: how often and how the run is applied, the time the next run is due
// (zero while a run is going on and for a schedule that is paused) and whether the schedule is paused (SchedulePause runs in a row that
// came to nothing; a person's run of the source starts it again).
type SourceSchedule struct {
	Every  time.Duration
	Apply  string
	NextAt time.Time
	Paused bool
}

// SourceDataset is a dataset of a source by what it is called and how it is received, without its columns.
type SourceDataset struct {
	ID          string
	Name        string
	Kind        string
	ReceiveMode string
	// Capabilities are what the server works out the dataset can do (DatasetCapabilities).
	Capabilities []string
}

// RunRef is a run another record points at: the newest run of a source, in any KG. EndedAt is zero while the run is not over.
type RunRef struct {
	ID        RunID
	KG        string
	Stage     string
	StartedAt time.Time
	EndedAt   time.Time
}

// Catalog is what a Sources may also give: the sources of the definitions, read without opening the secrets or looking up a name. A
// Sources without it is asked for a whole Begin and its plans, which does more than a read of the sources needs.
type Catalog interface {
	Defined(ctx context.Context) ([]ingest.Source, error)
}

// Sources reads the sources of the definitions as they are now, by their ids, each with the run it had last. A server whose definitions
// hold no source gives none.
func (s *Service) Sources(ctx context.Context) ([]SourceInfo, error) {
	defined, err := s.defined(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SourceInfo, 0, len(defined))
	for _, src := range defined {
		info, err := s.infoOf(ctx, src)
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, nil
}

// Source reads one source of the definitions. A source that is not in them, or has no mapping, is not found.
func (s *Service) Source(ctx context.Context, id string) (SourceInfo, error) {
	defined, err := s.defined(ctx)
	if err != nil {
		return SourceInfo{}, err
	}
	for _, src := range defined {
		if src.ID == id {
			return s.infoOf(ctx, src)
		}
	}
	return SourceInfo{}, kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q with a mapping", id)
}

// defined is the sources of the definitions that have a mapping, each once, sorted by their ids.
func (s *Service) defined(ctx context.Context) ([]ingest.Source, error) {
	var all []ingest.Source
	if c, ok := s.cfg.Sources.(Catalog); ok {
		var err error
		if all, err = c.Defined(ctx); err != nil {
			return nil, err
		}
	} else {
		setup, err := s.cfg.Sources.Begin(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range setup.Plans() {
			all = append(all, p.Source)
		}
		if err := setup.Close(); err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	out := make([]ingest.Source, 0, len(all))
	for _, src := range all {
		if !seen[src.ID] {
			seen[src.ID] = true
			out = append(out, src)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// infoOf is what a reader sees of a source: the summary of its definition and its newest run.
func (s *Service) infoOf(ctx context.Context, src ingest.Source) (SourceInfo, error) {
	info := SourceInfo{ID: src.ID, Name: src.Name, Adapter: src.Adapter, Collector: src.Collector, Disabled: src.Disabled, Revision: ingest.SourceRevisionOf(src),
		Datasets: make([]SourceDataset, 0, len(src.Datasets)), Windows: src.Windows}
	if until, open := s.BreakerOpenUntil(src.ID); open {
		info.BreakerUntil = until
	}
	if c, ok := s.Connection(src.ID); ok {
		info.Connection = &c
	}
	for _, d := range src.Datasets {
		info.Datasets = append(info.Datasets, SourceDataset{ID: d.ID, Name: d.Name, Kind: d.Kind, ReceiveMode: d.ReceiveMode, Capabilities: SourceDatasetCapabilities(src, d)})
	}
	recent, err := s.cfg.Store.ListRuns(ctx, ingest.RunFilter{Source: src.ID, Limit: SchedulePause})
	if err != nil {
		return SourceInfo{}, err
	}
	if len(recent) > 0 {
		r := recent[0]
		info.LastRun = &RunRef{ID: r.No, KG: kgText(r.KG), Stage: string(r.Stage), StartedAt: r.StartedAt, EndedAt: r.EndedAt}
	}
	if src.Schedule != nil {
		info.Schedule = scheduleOf(src, recent)
	}
	if src.Adapter == ingest.AdapterKafka {
		info.Kafka = s.kafkaStatus(src)
	}
	if info.Signal, err = s.signalOf(ctx, src); err != nil {
		return SourceInfo{}, err
	}
	return info, nil
}

// KafkaStatus is the consumer of a Kafka source as a reader sees it (ingest.KafkaStatus), under a name the routes can use without the package of the rules.
type KafkaStatus = ingest.KafkaStatus

// kafkaStatus is the consumer of a Kafka source as it is now. A source that is disabled has none and is stopped; a server that runs no consumer (it is
// started without the reading of sources) says nothing.
func (s *Service) kafkaStatus(src ingest.Source) *ingest.KafkaStatus {
	if src.Disabled {
		return &ingest.KafkaStatus{State: ingest.KafkaStopped, Group: kafkaGroup(src)}
	}
	if s.cfg.Hold != nil && s.cfg.Hold(src.ID) {
		return &ingest.KafkaStatus{State: ingest.KafkaStopped, Reason: ingest.KafkaReasonHeld, Group: kafkaGroup(src)}
	}
	if s.cfg.KafkaStatus == nil {
		return nil
	}
	if st, ok := s.cfg.KafkaStatus(src.ID); ok {
		return &st
	}
	return &ingest.KafkaStatus{State: ingest.KafkaConnecting, Group: kafkaGroup(src)}
}

func kafkaGroup(src ingest.Source) string {
	if src.Kafka == nil {
		return ""
	}
	return src.Kafka.GroupOrDefault(src.ID)
}

// MappingSuggestion is what Suggest gives: the suggestion of the rules of ingest, under a name the routes can use without the package of the rules.
type MappingSuggestion = ingest.MappingSuggestion

// DatasetCandidates is what SuggestDatasets gives, under a name the routes can use.
type DatasetCandidates = ingest.DatasetCandidates

// SuggestDatasets finds the datasets of a source of the definitions that may give an attribute of an object type (REQ-227). It reads the definitions and the model
// only, as Suggest does; a source that is not in the definitions is not found.
func (s *Service) SuggestDatasets(ctx context.Context, sourceID, objectType, attribute string) (DatasetCandidates, error) {
	defined, err := s.defined(ctx)
	if err != nil {
		return DatasetCandidates{}, err
	}
	for _, src := range defined {
		if src.ID == sourceID {
			return ingest.SuggestDatasets(s.cfg.Registry, src, objectType, attribute)
		}
	}
	return DatasetCandidates{}, kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q with a mapping", sourceID)
}

// AttributeSuggestion and IdentitySuggestion are the parts of a MappingSuggestion.
type (
	AttributeSuggestion = ingest.AttributeSuggestion
	IdentitySuggestion  = ingest.IdentitySuggestion
)

// Suggest suggests how the columns of a dataset of a source of the definitions map to an object type of the model (REQ-227). It reads the
// definitions and the model only: no cell of the source, no secret and no outside request. A source that is not in the definitions, or has
// no mapping, and a dataset it does not have, are not found; a type of the model that does not exist is an invalid value.
func (s *Service) Suggest(ctx context.Context, sourceID, datasetID, objectType string) (MappingSuggestion, error) {
	defined, err := s.defined(ctx)
	if err != nil {
		return MappingSuggestion{}, err
	}
	for _, src := range defined {
		if src.ID == sourceID {
			return ingest.SuggestMapping(s.cfg.Registry, src, datasetID, objectType)
		}
	}
	return MappingSuggestion{}, kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q with a mapping", sourceID)
}

// ResetBreaker closes the breaker of a source, so that it is reached again at once; it says whether the source had failures counted against it. The breaker is
// in the memory of the server that reaches the source, so it is that server that is asked.
func (s *Service) ResetBreaker(source string) bool { return s.breaker.Reset(source) }
