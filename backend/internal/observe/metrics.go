package observe

import (
	"fmt"
	"regexp"
	"sort"
	"time"
)

// The kinds of resource a signal or a health row is about (data-observability.md 3). The ids are the ids of the definitions, never the name of a row.
const (
	ResSource     = "source"
	ResDataset    = "dataset"
	ResFeed       = "feed"
	ResPipeline   = "pipeline"
	ResObjectType = "object_type"
	ResAttribute  = "attribute"
	ResLinkType   = "link_type"
	ResKG         = "kg"
)

// The kinds of a metric: a counter adds up over windows, a gauge keeps the last value, a ratio keeps its numerator and denominator.
const (
	Counter = "counter"
	Gauge   = "gauge"
	Ratio   = "ratio"
)

// The windows a point is about: one run, one measure of a KG (the quality of a KG at a change number or a sealed version), or one evaluation of the
// health (the freshness at a moment).
const (
	WindowRun     = "run"
	WindowVersion = "version"
	WindowEval    = "eval"
)

// Metric is one name of the closed list, with its area in the eight areas of the design (connection, collection, validity, pipeline, objects, links and
// groups, changes, use), its kind, its unit and the resources it may be about.
type Metric struct {
	Name      string   `json:"name"`
	Area      string   `json:"area"`
	Kind      string   `json:"kind"`
	Unit      string   `json:"unit"`
	Resources []string `json:"resources"`
	// Window is the window the point of the metric is made in.
	Window string `json:"window"`
	// Meaning is one line for a reader of the catalog.
	Meaning string `json:"meaning"`
}

// The names of the metrics this unit gives. A name is never renamed or given another meaning.
const (
	MRunResult        = "run_result"
	MRunDuration      = "run_duration_s"
	MStageDuration    = "stage_duration_s"
	MErrorCount       = "error_count"
	MApplyHeld        = "apply_held"
	MRecordsReceived  = "records_received"
	MUnreadable       = "unreadable_records"
	MCaptureComplete  = "capture_complete"
	MFreshnessAge     = "freshness_age"
	MExpectationViol  = "expectation_violated"
	MRecordOutcome    = "record_outcome"
	MReconciliation   = "reconciliation_balanced"
	MProblemRecords   = "problem_records"
	MWaitingRecords   = "waiting_records"
	MWaitingAge       = "waiting_age"
	MObjectsCreated   = "objects_created"
	MObjectsUpdated   = "objects_updated"
	MObjectsRetired   = "objects_retired"
	MLinksCreated     = "links_created"
	MLinksRemoved     = "links_removed"
	MObjectsTotal     = "objects_total"
	MAttributeFill    = "attribute_fill"
	MGradeFact        = "grade_fact"
	MGradeAssumed     = "grade_assumed"
	MGradeUnknown     = "grade_unknown"
	MOrphanObjects    = "orphan_objects"
	MDuplicateObjects = "duplicate_objects"
	MSourceConflicts  = "source_conflicts"
	MStreamLag        = "stream_lag_s"
	MStreamReceived   = "stream_events_received"
	MStreamApplied    = "stream_events_applied"
	MStreamFailures   = "stream_failures"
	// The signals of the consumer of a Kafka source (ADR-0231). The events it hands to the stream are counted by stream_events_received like any others.
	MKafkaLag             = "kafka_consumer_lag"
	MKafkaReadDelay       = "kafka_read_delay_s"
	MKafkaConnectFailures = "kafka_connect_failures"
	MKafkaProblems        = "kafka_problem_messages"
)

// QualityMetrics are the metrics of the quality of a KG (REQ-150), in the order the quality route gives them by default.
var QualityMetrics = []string{MAttributeFill, MGradeFact, MGradeAssumed, MGradeUnknown, MOrphanObjects, MDuplicateObjects, MSourceConflicts, MObjectsTotal, MFreshnessAge}

var catalog = []Metric{
	{MRunResult, "pipeline", Gauge, "count", []string{ResPipeline}, WindowRun, "how a run of the source ended; the detail is succeeded, failed, canceled or awaiting; the numerator and denominator are the datasets read whole and all of them"},
	{MRunDuration, "collection", Gauge, "seconds", []string{ResPipeline}, WindowRun, "how long a run took from its start to its end"},
	{MStageDuration, "pipeline", Gauge, "seconds", []string{ResPipeline}, WindowRun, "how long a step of the run took; the detail is the step"},
	{MErrorCount, "pipeline", Counter, "count", []string{ResPipeline}, WindowRun, "a run that failed or was stopped; the detail is its code"},
	{MApplyHeld, "pipeline", Gauge, "count", []string{ResPipeline}, WindowRun, "the apply was held by a safeguard or waits for a person; the detail is the code of the safeguard"},
	{MRecordsReceived, "collection", Counter, "records", []string{ResDataset}, WindowRun, "records the run received of a dataset"},
	{MUnreadable, "collection", Counter, "records", []string{ResDataset}, WindowRun, "records of a dataset that could not be read"},
	{MCaptureComplete, "collection", Gauge, "0/1", []string{ResDataset}, WindowRun, "1 when the dataset was read to its end"},
	{MFreshnessAge, "collection", Ratio, "ratio", []string{ResSource}, WindowEval, "time since the last whole read of a source over its period; above 1 it is late, above 2 it is stale"},
	{MExpectationViol, "validity", Counter, "records", []string{ResDataset}, WindowRun, "records that broke an expectation the safeguards judged; the detail is the kind of the expectation"},
	{MRecordOutcome, "pipeline", Counter, "records", []string{ResDataset}, WindowRun, "records by their end: used, filtered, problem or unused"},
	{MReconciliation, "pipeline", Gauge, "0/1", []string{ResDataset}, WindowRun, "1 when the four ends of the records add up to the records received"},
	{MProblemRecords, "validity", Counter, "records", []string{ResPipeline}, WindowRun, "problems the run gave records; the detail is the kind of the problem"},
	{MWaitingRecords, "validity", Counter, "records", []string{ResPipeline}, WindowRun, "rows of the run that wait for a source that is not collected, so that they are no problems; the detail is the reason that source is not collected (not_yet_ingested, source_disabled, source_held), a colon and the id of the source waited for. A row that waits for two sources is counted for each"},
	{MWaitingAge, "validity", Ratio, "ratio", []string{ResSource}, WindowEval, "how long a source's rows have waited for another source, over the time after which the wait is too long; the detail is the reason, a colon and the source waited for; above 1 the wait is too long"},
	{MObjectsCreated, "objects", Counter, "objects", []string{ResObjectType}, WindowRun, "objects a run added to the KG"},
	{MObjectsUpdated, "objects", Counter, "objects", []string{ResObjectType}, WindowRun, "objects a run changed in the KG"},
	{MObjectsRetired, "objects", Counter, "objects", []string{ResObjectType}, WindowRun, "objects a run retired from the KG"},
	{MLinksCreated, "links and groups", Counter, "links", []string{ResLinkType}, WindowRun, "links a run added to the KG"},
	{MLinksRemoved, "links and groups", Counter, "links", []string{ResLinkType}, WindowRun, "links a run removed from the KG"},
	{MObjectsTotal, "objects", Gauge, "objects", []string{ResObjectType}, WindowVersion, "objects of a type in the KG at the point it was measured"},
	{MAttributeFill, "objects", Ratio, "ratio", []string{ResAttribute}, WindowVersion, "objects of the type that have a value of the attribute, over the objects of the type"},
	{MGradeFact, "objects", Ratio, "ratio", []string{ResAttribute}, WindowVersion, "objects whose value of the attribute is a fact, over the objects of the type"},
	{MGradeAssumed, "objects", Ratio, "ratio", []string{ResAttribute}, WindowVersion, "objects whose value of the attribute is assumed, over the objects of the type"},
	{MGradeUnknown, "objects", Ratio, "ratio", []string{ResAttribute}, WindowVersion, "objects whose value of the attribute is unknown or missing, over the objects of the type"},
	{MOrphanObjects, "objects", Ratio, "ratio", []string{ResObjectType}, WindowVersion, "objects of the type that no link reaches, over the objects of the type"},
	{MDuplicateObjects, "objects", Gauge, "objects", []string{ResObjectType}, WindowVersion, "objects of the type that share their name with an earlier one (an assumption of what a duplicate is)"},
	{MSourceConflicts, "objects", Gauge, "problems", []string{ResKG}, WindowVersion, "records the latest runs of the sources lost to another source's value"},
	{MStreamLag, "collection", Gauge, "seconds", []string{ResPipeline}, WindowRun, "how long the events a stream run applied had waited since they were received, the longest of them (ADR-0227); of a stream, one point for each minute, the longest wait of the events applied in it (ADR-0228)"},
	{MStreamReceived, "collection", Counter, "events", []string{ResDataset}, WindowRun, "events a stream of the dataset received in the minute; a point for each minute that had some, with no run (ADR-0228)"},
	{MStreamApplied, "collection", Counter, "events", []string{ResDataset}, WindowRun, "events of the dataset that the runs of a stream applied in the minute; a point for each minute that had some, with no run (ADR-0228)"},
	{MStreamFailures, "pipeline", Counter, "runs", []string{ResPipeline}, WindowRun, "runs of a stream that failed in the minute; a point for each minute that had some, with no run (ADR-0228)"},
	{MKafkaLag, "collection", Gauge, "messages", []string{ResDataset}, WindowRun, "messages of the topic of the dataset that the consumer group has not read yet, at the last look in the minute (ADR-0231); a point for each minute"},
	{MKafkaReadDelay, "collection", Gauge, "seconds", []string{ResPipeline}, WindowRun, "how long the oldest message of a batch the consumer of a Kafka source read waited in its topic, by the time the broker gave it, the longest of the minute (ADR-0231)"},
	{MKafkaConnectFailures, "pipeline", Counter, "connections", []string{ResPipeline}, WindowRun, "connections of the consumer of a Kafka source to a broker that failed in the minute (ADR-0231)"},
	{MKafkaProblems, "validity", Counter, "messages", []string{ResDataset}, WindowRun, "messages of the topic of the dataset that were passed over because they are no JSON object (ADR-0231)"},
}

// Catalog is the closed list of the metrics, in the order of this file.
func Catalog() []Metric {
	out := make([]Metric, len(catalog))
	copy(out, catalog)
	return out
}

// MetricByName finds a metric of the catalog.
func MetricByName(name string) (Metric, bool) {
	for _, m := range catalog {
		if m.Name == name {
			return m, true
		}
	}
	return Metric{}, false
}

// MetricNames are the names of the catalog sorted.
func MetricNames() []string {
	out := make([]string, 0, len(catalog))
	for _, m := range catalog {
		out = append(out, m.Name)
	}
	sort.Strings(out)
	return out
}

// safeText is what an id or a detail may be made of: the ids of the definitions, the names of the model and the closed codes. A space or a quote is
// not in it, so a cell of a source or a sentence cannot be written as a signal.
var safeText = regexp.MustCompile(`^[A-Za-z0-9_.:/#@+-]{1,200}$`)

// SafeText says whether the text can be an id or a detail of a signal.
func SafeText(s string) bool { return safeText.MatchString(s) }

func resourceKind(kind string) bool {
	switch kind {
	case ResSource, ResDataset, ResFeed, ResPipeline, ResObjectType, ResAttribute, ResLinkType, ResKG:
		return true
	}
	return false
}

// Signal is one point of a metric about one resource in one window (data-observability.md 4.1, `metric_point`). Ratio is a ratio: Value is Num over Den, and
// Num and Den are kept so that a comparison can tell a changed denominator. Version is the sealed version of the KG the point was measured at (empty when
// the head was measured), Seq the change number it stands for.
type Signal struct {
	KG     string    `json:"kg"`
	Kind   string    `json:"resource_kind"`
	ID     string    `json:"resource_id"`
	Detail string    `json:"detail_key"`
	Metric string    `json:"metric"`
	Window string    `json:"window"`
	At     time.Time `json:"at"`
	Value  float64   `json:"value"`
	Num    int64     `json:"numerator"`
	Den    int64     `json:"denominator"`
	Run    int64     `json:"run_id"`
	// Set is the number of the definition set the point was made with (0 when unknown).
	Set     int64  `json:"definition_set"`
	Version string `json:"kg_version"`
	Seq     int64  `json:"change_seq"`
}

// Validate checks the signal against the catalog and the closed texts.
func (s Signal) Validate() error {
	m, ok := MetricByName(s.Metric)
	if !ok {
		return fmt.Errorf("the metric %q is not in the catalog", s.Metric)
	}
	if !resourceKind(s.Kind) || !contains(m.Resources, s.Kind) {
		return fmt.Errorf("the metric %q is not about a resource of the kind %q", s.Metric, s.Kind)
	}
	if s.Window != m.Window {
		return fmt.Errorf("the metric %q is made in the window %q, not %q", s.Metric, m.Window, s.Window)
	}
	return s.validateBody()
}

// validateBody checks what is left of the signal once the catalog has agreed to its metric: where, what detail, when and how much.
func (s Signal) validateBody() error {
	if s.KG == "" || !SafeText(s.ID) {
		return fmt.Errorf("the signal %q has no KG or its resource id is not a plain id", s.Metric)
	}
	if s.Detail != "" && !SafeText(s.Detail) {
		return fmt.Errorf("the detail of the signal %q is not a plain id or code", s.Metric)
	}
	if s.At.IsZero() {
		return fmt.Errorf("the signal %q has no time", s.Metric)
	}
	if s.Value != s.Value || s.Value > 1e18 || s.Value < -1e18 {
		return fmt.Errorf("the signal %q has no finite value", s.Metric)
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ratio makes the signal of a ratio.
func ratio(base Signal, num, den int64) Signal {
	base.Num, base.Den = num, den
	if den > 0 {
		base.Value = float64(num) / float64(den)
	}
	return base
}
