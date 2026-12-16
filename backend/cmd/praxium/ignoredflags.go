package main

import (
	"fmt"
	"log/slog"
)

// ignoredFlags are the flags on the command line that this start does not use, one line each. They are no mistake that stops
// the start (the same command line may serve several set-ups), but a flag that does nothing is not left unsaid.
func ignoredFlags(o serveOptions) []string {
	var notes []string
	say := func(flag, needs string) {
		notes = append(notes, fmt.Sprintf("-%s is ignored: it needs %s", flag, needs))
	}
	if o.storeDataDir == "" {
		for _, f := range []string{"solo-approval", "auto-merge"} {
			if o.given[f] {
				say(f, "-store-data-dir, the folder of the definitions")
			}
		}
	}
	if o.given["definitions-poll"] && (o.store != storePostgres || o.storeDataDir == "") {
		say("definitions-poll", "-store postgres with -store-data-dir")
	}
	if o.store != storePostgres {
		for _, f := range []string{"store-read-dsn-file", "store-write-conns", "store-read-conns", "store-query-conns", "store-new-conns-per-second",
			"store-tcp-keepalive-idle", "store-tcp-keepalive-interval", "store-tcp-keepalive-count", "store-tcp-user-timeout"} {
			if o.given[f] {
				say(f, "-store postgres")
			}
		}
	}
	return notes
}

// warnIgnored writes one warning to the log for each flag this start does not use.
func warnIgnored(log *slog.Logger, o serveOptions) {
	for _, note := range ignoredFlags(o) {
		log.Warn(note)
	}
}
