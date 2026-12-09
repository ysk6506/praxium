package main

import (
	"os"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// What `praxium ingest run` hands to the service of the runs besides the store: the name it holds runs as and the safeguards of its policy.

// cliOwner is the name the command line holds runs as.
func cliOwner(w wiring) string {
	hostname := w.hostname
	if hostname == nil {
		hostname = os.Hostname
	}
	if host, err := hostname(); err == nil && host != "" && instanceWord.MatchString(host) {
		return cliOwnerPrefix + host
	}
	return cliOwnerPrefix + "localhost"
}

// cliGuards gives each run the safeguards with the policy of the command line (ingestion-service.md 7.4): a mass loss and a run with no
// dataset read stop it, unless -accept names them.
func cliGuards(live ingest.LiveCounter) func(accept []string) ingest.Guard {
	return func(accept []string) ingest.Guard {
		policy, err := ingest.CommandLinePolicy(accept)
		if err != nil {
			return &ingest.Safeguard{Live: live}
		}
		return &ingest.Safeguard{Policy: policy, Live: live}
	}
}
