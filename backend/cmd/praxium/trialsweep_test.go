package main

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// trialSweeps is a store of trials that keeps the sweeps it was asked for and does nothing else.
type trialSweeps struct {
	trialStore
	mu    sync.Mutex
	asked []string
	lost  []string
}

func (s *trialSweeps) SweepTrials(_ context.Context, _ time.Time, owner string, lost json.RawMessage) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, owner)
	s.lost = append(s.lost, string(lost))
	return 0, nil
}

func (s *trialSweeps) owners() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.asked...)
}

// [REQ-1632]
// A server that starts ends the open trials of its own name as failed with the code of a server that stopped, and from then on lets go of the schemas
// without an owner and of the rows whose time is up once a minute.
func TestTheServerEndsItsLostTrialsAtTheStartAndSweepsEveryMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		store, h := &trialSweeps{}, &trialHolder{}
		h.set(ctx, store, "server-a", httpapi.TrialLimits{}, nil)
		d := newTrialDesk(h, trialParts{clock: kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)), log: slog.New(slog.DiscardHandler)})
		if got := store.owners(); len(got) != 1 || got[0] != "server-a" || !strings.Contains(store.lost[0], `"code":"ingest_trial_server_stopped"`) {
			t.Fatalf("the sweep of the start: %v %v", got, store.lost)
		}
		for minutes := 1; minutes <= 2; minutes++ {
			time.Sleep(time.Minute)
			synctest.Wait()
			if got := store.owners(); len(got) != 1+minutes || got[minutes] != "" || store.lost[minutes] != "" {
				t.Fatalf("after %d minutes: %v %v", minutes, got, store.lost)
			}
		}
		stop()
		d.close()
	})
}

// [REQ-1633]
// The limits of the trials are seven flags of the server; with none of them given they are the defaults and the caps.
func TestTheLimitsOfTheTrialsAreSevenFlagsWithDefaults(t *testing.T) {
	parse := func(args ...string) httpapi.TrialLimits {
		var o trialOptions
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		addTrialFlags(fs, &o)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		l, err := o.limits()
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	want := httpapi.TrialLimits{MaxRequests: 300, MaxRequestsCap: 2000, MaxRecords: 1000, MaxRecordsCap: 20000, MaxSeconds: 120, MaxSecondsCap: 600, MaxConcurrent: 2}
	if got := parse(); got != want {
		t.Errorf("the defaults: %+v", got)
	}
	want = httpapi.TrialLimits{MaxRequests: 1, MaxRequestsCap: 2, MaxRecords: 3, MaxRecordsCap: 4, MaxSeconds: 5, MaxSecondsCap: 6, MaxConcurrent: 7}
	if got := parse("-trial-max-requests=1", "-trial-max-requests-cap=2", "-trial-max-records=3", "-trial-max-records-cap=4", "-trial-max-seconds=5",
		"-trial-max-seconds-cap=6", "-trial-max-concurrent=7"); got != want {
		t.Errorf("the flags: %+v", got)
	}
}
