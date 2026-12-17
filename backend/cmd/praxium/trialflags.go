package main

import (
	"flag"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The settings of the trial ingests (ADR-0245, ADR-0241 decision 3). A zero flag is the default; a request may ask for less than the default or more up to the
// cap, never more than the cap.

// The defaults and the caps of a trial.
const (
	defaultTrialRequests = 300
	capTrialRequests     = 2000
	defaultTrialRecords  = 1000
	capTrialRecords      = 20000
	defaultTrialSeconds  = 120
	capTrialSeconds      = 600
	defaultTrialRunning  = 2
)

type trialOptions struct {
	requests, requestsCap int
	records, recordsCap   int
	seconds, secondsCap   int
	concurrent            int
}

func addTrialFlags(fs *flag.FlagSet, o *trialOptions) {
	fs.IntVar(&o.requests, "trial-max-requests", 0, "-source-ingestion: how many requests (pages) a trial ingest makes when its request names no limit (default 300)")
	fs.IntVar(&o.requestsCap, "trial-max-requests-cap", 0, "-source-ingestion: the most requests a trial ingest may ask for (default 2000)")
	fs.IntVar(&o.records, "trial-max-records", 0, "-source-ingestion: how many records of each dataset a trial ingest reads when its request names no limit (default 1000)")
	fs.IntVar(&o.recordsCap, "trial-max-records-cap", 0, "-source-ingestion: the most records, over all the datasets, a trial ingest may read (default 20000)")
	fs.IntVar(&o.seconds, "trial-max-seconds", 0, "-source-ingestion: how many seconds a trial ingest reads when its request names no limit (default 120)")
	fs.IntVar(&o.secondsCap, "trial-max-seconds-cap", 0, "-source-ingestion: the most seconds a trial ingest may ask for (default 600)")
	fs.IntVar(&o.concurrent, "trial-max-concurrent", 0, "-source-ingestion: how many trial ingests the server runs at once (default 2)")
}

// given is the name of the first flag of the trials that has a value, "" when none has.
func (o trialOptions) given() string {
	for _, f := range []struct {
		name string
		v    int
	}{{"trial-max-requests", o.requests}, {"trial-max-requests-cap", o.requestsCap}, {"trial-max-records", o.records}, {"trial-max-records-cap", o.recordsCap},
		{"trial-max-seconds", o.seconds}, {"trial-max-seconds-cap", o.secondsCap}, {"trial-max-concurrent", o.concurrent}} {
		if f.v != 0 {
			return f.name
		}
	}
	return ""
}

// limits gives the limits of the server with the defaults put in; a default over its cap or a number below zero is a mistake of the operator.
func (o trialOptions) limits() (httpapi.TrialLimits, error) {
	l := httpapi.TrialLimits{
		MaxRequests: orDefault(o.requests, defaultTrialRequests), MaxRequestsCap: orDefault(o.requestsCap, capTrialRequests),
		MaxRecords: orDefault(o.records, defaultTrialRecords), MaxRecordsCap: orDefault(o.recordsCap, capTrialRecords),
		MaxSeconds: orDefault(o.seconds, defaultTrialSeconds), MaxSecondsCap: orDefault(o.secondsCap, capTrialSeconds),
		MaxConcurrent: orDefault(o.concurrent, defaultTrialRunning),
	}
	for _, c := range []struct {
		name         string
		got, capping int
	}{{"trial-max-requests", l.MaxRequests, l.MaxRequestsCap}, {"trial-max-records", l.MaxRecords, l.MaxRecordsCap}, {"trial-max-seconds", l.MaxSeconds, l.MaxSecondsCap}} {
		if c.got < 1 || c.got > c.capping {
			return l, kernel.Errorf(kernel.CodeInvalidValue, "-%s must be from 1 to its cap (%d)", c.name, c.capping)
		}
	}
	if l.MaxConcurrent < 1 || l.MaxRecordsCap < 1 {
		return l, kernel.Errorf(kernel.CodeInvalidValue, "-trial-max-concurrent and the caps must be 1 or more")
	}
	return l, nil
}

func orDefault(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}
