package main

import (
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The flags of the reading of sources by a server (ADR-0133, source-editing.md 5.3). The reading is off unless
// -source-ingestion is given, in every mode, and then nothing of it is put together: no secret file is opened and no
// definition is read.

// sourceOptions are the flags of the reading of sources.
type sourceOptions struct {
	enabled bool
	// keyFile is the master key file that opens the secrets of the sources (-secrets-key-file).
	keyFile string
	// webhookKeyFile is the webhook key file that seals the keys of the receiving webhooks (-webhook-key-file); "" is the file in the user's configuration folder.
	webhookKeyFile string
	// hashKeyFile is the hash key file of the installation, the key the confidential values of the KGs are hashed with (-hash-key-file, ADR-0244); "" is the file in the user's configuration folder.
	hashKeyFile string
	// plaintextRanges and denyRanges are the lists of the operator, as written (egress.ParseRanges reads them).
	plaintextRanges, denyRanges string
	// instance is the name the server holds the runs as (-instance-name, ADR-0134); "" is the host name and the port it listens on.
	instance string
	// inbox is the input folder the file sources read from (-source-inbox, REQ-447).
	inbox string
	// checkEvery is how often the connection of every source is checked (-source-check-every); 0 is never.
	checkEvery time.Duration
	// alertRoutes is the file of the routes alerts are handed over to (-alert-routes, ADR-0216); alertBeat is how often a heartbeat goes to each (-alert-heartbeat-every).
	alertRoutes string
	alertBeat   time.Duration
	// streamEvery is how long the oldest gathered event of a stream waits for more before a run applies them (-stream-apply-every, ADR-0227); 0 is the default.
	streamEvery time.Duration
	// trial are the settings of the trial ingests (ADR-0245).
	trial trialOptions
}

func addSourceFlags(fs *flag.FlagSet, o *sourceOptions) {
	fs.BoolVar(&o.enabled, "source-ingestion", false, "read the sources of the definitions in -store-data-dir (needs -store postgres, -store-data-dir and -secrets-key-file; off by default)")
	fs.StringVar(&o.keyFile, "secrets-key-file", "", "-source-ingestion: the master key file that opens the secrets of the sources, outside the data folder (one link is followed)")
	fs.StringVar(&o.webhookKeyFile, "webhook-key-file", "", "-source-ingestion: the webhook key file that seals the keys of the receiving webhooks made by POST /v1/sources/{id}/webhook-keys, outside the data folder; made the first time a key is issued (default: <your configuration folder>/praxium/keys/<token of the data folder>.webhook.key, the file praxium secret webhook-issue uses without -secrets-key-file)")
	fs.StringVar(&o.hashKeyFile, "hash-key-file", "", "-source-ingestion: the hash key file of the installation, the key the confidential values of the KGs are hashed with; made the first time a new KG is read into, kept outside the database (default: <your configuration folder>/praxium/keys/<token of the installation>.hash.key)")
	fs.StringVar(&o.plaintextRanges, "source-plaintext-ranges", "", "-source-ingestion: IP addresses and ranges (CIDR, comma separated) a source may be reached at without TLS, besides the loopback")
	fs.StringVar(&o.denyRanges, "source-deny-ranges", "", "-source-ingestion: IP addresses and ranges (CIDR, comma separated) no source may be reached at, besides those always refused")
	fs.StringVar(&o.inbox, "source-inbox", "", "-source-ingestion: the input folder file sources read from, by the plain file names their definitions give; outside -store-data-dir and the folder of -secrets-key-file")
	fs.DurationVar(&o.checkEvery, "source-check-every", 0, "-source-ingestion: check the connection of every source this often, such as 15m, and leave alone a source that fails again and again (default: never)")
	fs.StringVar(&o.alertRoutes, "alert-routes", "", "-source-ingestion: the JSON file of the routes alerts are handed over to by webhook: {\"routes\": [{\"route\": \"<routing key>\", \"url\": \"<address>\", \"secret\": \"<id of a token secret that signs the message>\"}]} (default: none, the alerts are still told by the stream of events)")
	fs.DurationVar(&o.alertBeat, "alert-heartbeat-every", 0, "-alert-routes: how often a heartbeat is sent to each route, at least a minute (default 5m)")
	fs.DurationVar(&o.streamEvery, "stream-apply-every", 0, "-source-ingestion: how long the events a source gets by POST /v1/sources/{id}/datasets/{id}/change-events wait for more before a run applies them, from 1s to 1m (default 2s)")
	addTrialFlags(fs, &o.trial)
	fs.StringVar(&o.instance, "instance-name", "", "-source-ingestion: the name this server holds the runs of the sources as, the same from one start to the next "+
		"(in Kubernetes the name of the pod); a server takes over at once the runs left under its name (default: the host name and the port it listens on)")
}

// given is the name of the first flag of the reading of sources that has a value, "" when none has.
func (o sourceOptions) given() string {
	switch {
	case o.keyFile != "":
		return "secrets-key-file"
	case o.webhookKeyFile != "":
		return "webhook-key-file"
	case o.hashKeyFile != "":
		return "hash-key-file"
	case o.inbox != "":
		return "source-inbox"
	case o.plaintextRanges != "":
		return "source-plaintext-ranges"
	case o.denyRanges != "":
		return "source-deny-ranges"
	case o.instance != "":
		return "instance-name"
	case o.checkEvery != 0:
		return "source-check-every"
	case o.alertRoutes != "":
		return "alert-routes"
	case o.alertBeat != 0:
		return "alert-heartbeat-every"
	case o.streamEvery != 0:
		return "stream-apply-every"
	}
	return o.trial.given()
}

// ranges reads the two lists of the operator. A name is not taken, as egress.ParseRanges says.
func (o sourceOptions) ranges() (plain, deny []netip.Prefix, err error) {
	if plain, err = egress.ParseRanges(o.plaintextRanges); err != nil {
		return nil, nil, kernel.Wrap(kernel.CodeInvalidValue, err, "-source-plaintext-ranges")
	}
	if deny, err = egress.ParseRanges(o.denyRanges); err != nil {
		return nil, nil, kernel.Wrap(kernel.CodeInvalidValue, err, "-source-deny-ranges")
	}
	return plain, deny, nil
}

// instanceWord is the form of the name a server holds runs as: a pod name or a host name, and a port.
var instanceWord = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// checkSourceFlags checks the flags of the reading of sources before anything is opened. Without -source-ingestion its
// flags are refused (a key file given to a server that reads no source is a mistake worth telling). With it the server
// needs the PostgreSQL store (the runs are kept there), the data folder of the definitions and secrets, and the key file.
func checkSourceFlags(o serveOptions) error {
	s := o.sources
	if !s.enabled {
		if name := s.given(); name != "" {
			return kernel.Errorf(kernel.CodeInvalidValue, "-%s belongs to -source-ingestion, which is off", name)
		}
		return nil
	}
	switch {
	case o.store != storePostgres:
		return kernel.Errorf(kernel.CodeInvalidValue, "-source-ingestion needs -store postgres: the runs of the sources are kept in the PostgreSQL store")
	case o.storeDataDir == "":
		return kernel.Errorf(kernel.CodeInvalidValue, "-source-ingestion needs -store-data-dir: the folder of the definitions and secrets of the sources (praxium ingest import, praxium secret put)")
	case s.keyFile == "":
		return kernel.Errorf(kernel.CodeInvalidValue, "-source-ingestion needs -secrets-key-file: the master key file that opens the secrets of the sources (praxium secret keygen makes one)")
	case s.checkTimings() != nil:
		return s.checkTimings()
	case s.instance != "" && !instanceWord.MatchString(s.instance):
		return kernel.Errorf(kernel.CodeInvalidValue, "-instance-name %q is not a name: letters, digits and . _ : - only, at most 128", s.instance)
	}
	if _, _, err := s.ranges(); err != nil {
		return err
	}
	return checkInbox(s.inbox, o.storeDataDir, s.keyFile)
}

// checkTimings judges the intervals of the flags: a connection check and a heartbeat of the alerts are a minute apart at least (0 is never, and for the
// heartbeat the default), and the wait of a stream is from a second to a minute.
func (s sourceOptions) checkTimings() error {
	if s.alertBeat != 0 && s.alertBeat < time.Minute {
		return kernel.Errorf(kernel.CodeInvalidValue, "-alert-heartbeat-every %s is too often: one minute at least", s.alertBeat)
	}
	if s.streamEvery != 0 && (s.streamEvery < time.Second || s.streamEvery > time.Minute) {
		return kernel.Errorf(kernel.CodeInvalidValue, "-stream-apply-every %s is out of range: from 1s to 1m (0 is the default, 2s)", s.streamEvery)
	}
	if s.checkEvery < 0 || (s.checkEvery > 0 && s.checkEvery < time.Minute) {
		return kernel.Errorf(kernel.CodeInvalidValue, "-source-check-every %s is too often: one minute at least (0 is never)", s.checkEvery)
	}
	return nil
}

// startSources puts the reading of sources together once the server listens, so that the address it listens on is the
// one no source may reach. Without -source-ingestion it does nothing at all.
func startSources(o serveOptions, d wiring, addr net.Addr, log *slog.Logger) error {
	_, err := assembleSources(o, d, addr, log)
	return err
}

// assembleSources is startSources that gives the kit it put together (nil without -source-ingestion), for the service of the runs.
func assembleSources(o serveOptions, d wiring, addr net.Addr, log *slog.Logger) (*sourceKit, error) {
	if !o.sources.enabled {
		return nil, nil
	}
	kit, err := newSourceKit(o, d, addr)
	if err != nil {
		return nil, err
	}
	kit.log = log
	log.Info("praxium reads the sources of the data folder", slog.String("data_dir", o.storeDataDir), slog.Int("own_database_endpoints", len(kit.ownDB)))
	if kit.inbox != nil {
		log.Info("praxium reads the files of file sources from the input folder", slog.String("source_inbox", kit.inbox.Dir()))
	}
	if d.sourcesReady != nil {
		d.sourcesReady(kit)
	}
	return kit, nil
}

// checkInbox checks the input folder (REQ-447): it is a folder that exists, and it holds neither the data folder (the definitions and the secrets) nor the
// folder of the master key, and neither of them holds it: a definition that names a file of the input folder could then name a secret or a key. A link is
// followed to the real place before the places are compared. No folder is no input folder, which is no error: file sources then are not read by the server.
func checkInbox(inbox, dataDir, keyFile string) error {
	if inbox == "" {
		return nil
	}
	real, err := realFolder(inbox)
	if err != nil {
		return kernel.Errorf(kernel.CodeInvalidValue, "-source-inbox is not a folder that exists: %s", errText(err))
	}
	for _, other := range []struct{ flag, path string }{{"-store-data-dir", dataDir}, {"the folder of -secrets-key-file", filepath.Dir(keyFile)}} {
		if other.path == "" || other.path == "." {
			continue
		}
		o, err := realFolder(other.path)
		if err != nil {
			continue // a folder that is not there cannot hold or be held by the input folder yet; the flag's own check says the rest
		}
		if within(real, o) || within(o, real) {
			return kernel.Errorf(kernel.CodeInvalidValue, "-source-inbox may not hold or be held by %s: the files of the input folder are what the definitions can name, and the definitions, the secrets and the key are not among them", other.flag)
		}
	}
	return nil
}

// realFolder is the absolute place of a folder with every link followed.
func realFolder(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("it is not a folder")
	}
	return real, nil
}

// within says whether the place a is the place b or is under it.
func within(a, b string) bool {
	rel, err := filepath.Rel(b, a)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
