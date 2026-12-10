package main

import (
	"flag"
	"time"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The settings of how much the events of the server tell (ADR-0224). The events are in the memory of one server, so what they tell often is kept down by
// these: a run tells how far its receiving has got at most every few seconds, and a KG tells that its metrics moved at most once in a period, and only
// when a series moved by more than a share.

// eventOptions are the flags of the events that tell of progress and of the metrics that moved.
type eventOptions struct {
	// progressEvery is the least time between two events of progress of one run (-event-progress-every); 0 is the default.
	progressEvery time.Duration
	// metricsThreshold is the share a series must move by to be told (-metrics-change-threshold); 0 is the default.
	metricsThreshold float64
	// metricsEvery is the least time between two events of the metrics of one KG (-metrics-change-every); 0 is the default.
	metricsEvery time.Duration
}

// The defaults and the bounds of the settings.
const (
	defaultProgressEvery = 2 * time.Second
	minProgressEvery     = 500 * time.Millisecond
	maxProgressEvery     = time.Minute
	minMetricsEvery      = time.Second
	maxMetricsEvery      = time.Hour
	minMetricsThreshold  = 0.01
	maxMetricsThreshold  = 100.0
)

func addEventFlags(fs *flag.FlagSet, o *eventOptions) {
	fs.DurationVar(&o.progressEvery, "event-progress-every", 0, "the least time between two events of the progress of one run (sync_run_progress), from 500ms to 1m (default 2s)")
	fs.Float64Var(&o.metricsThreshold, "metrics-change-threshold", 0, "how much a series of the metrics must move to be told by the event metrics_changed, as a share of its value (0.2 is a fifth), "+
		"counted as |new - told| / max(|told|, 1), from 0.01 to 100 (default 0.2)")
	fs.DurationVar(&o.metricsEvery, "metrics-change-every", 0, "the least time between two events metrics_changed of one KG, from 1s to 1h (default 15s)")
}

// progress is the least time between two events of progress of a run.
func (o eventOptions) progress() time.Duration {
	if o.progressEvery == 0 {
		return defaultProgressEvery
	}
	return o.progressEvery
}

// watchConfig is the settings of the watch over the signals (the clock and the way of the events are put in by the caller).
func (o eventOptions) watchConfig() observe.WatchConfig {
	return observe.WatchConfig{Threshold: o.metricsThreshold, Every: o.metricsEvery}
}

// settings are the numbers in force, with the defaults filled in, as GET /v1/capabilities tells them.
func (o eventOptions) settings() httpapi.EventSettings {
	s := httpapi.EventSettings{ProgressEvery: o.progress(), MetricsThreshold: o.metricsThreshold, MetricsEvery: o.metricsEvery}
	if s.MetricsThreshold == 0 {
		s.MetricsThreshold = observe.DefaultMetricsThreshold
	}
	if s.MetricsEvery == 0 {
		s.MetricsEvery = observe.DefaultMetricsEvery
	}
	return s
}

// check judges the flags.
func (o eventOptions) check() error {
	switch {
	case o.progressEvery != 0 && (o.progressEvery < minProgressEvery || o.progressEvery > maxProgressEvery):
		return kernel.Errorf(kernel.CodeInvalidValue, "-event-progress-every %s is out of range: from 500ms to 1m (0 is the default, 2s)", o.progressEvery)
	case o.metricsThreshold != 0 && (o.metricsThreshold < minMetricsThreshold || o.metricsThreshold > maxMetricsThreshold):
		return kernel.Errorf(kernel.CodeInvalidValue, "-metrics-change-threshold %v is out of range: from 0.01 to 100 (0 is the default, 0.2)", o.metricsThreshold)
	case o.metricsEvery != 0 && (o.metricsEvery < minMetricsEvery || o.metricsEvery > maxMetricsEvery):
		return kernel.Errorf(kernel.CodeInvalidValue, "-metrics-change-every %s is out of range: from 1s to 1h (0 is the default, 15s)", o.metricsEvery)
	}
	return nil
}
