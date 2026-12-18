package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/filesource"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpsource"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgsource"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// sourceRun is what one run reads by, taken when it starts (ADR-0133, ADR-0156): the bundle of the definitions the server holds
// once it followed the head, that is the plans of every mapping of the definition store compiled with their sources (the whole
// set the computation reads by, D3), the number and effective hash of that definition set (what the lease of the KG asks for, and
// the record of the run keeps), and the model they were compiled with; the secrets as they are now, the dialer of the run's egress
// policy, and the reader of each source, one for the run.
type sourceRun struct {
	plans    []*ingest.Plan
	sources  map[string]ingest.Source
	registry *model.Registry
	setNo    int64
	setHash  kernel.Hash
	bundle   *held
	bring    func(ctx context.Context, b *held, kg graph.KGID) error
	secrets  *secretStore
	dialer   *egress.Dialer
	kit      *sourceKit
	observer ingest.Observer
	readers  map[string]ingest.PageReader
	// who is the person who asked for what this run reads, when one did (a check or a sample); a run of the service is the server's.
	who string
	// release lets go of the bundle the server keeps for the run (ADR-0162); nil when none is kept.
	release func()
}

// beginRun takes what a run reads by. A definition store that has no source or does not compile, a secret store that
// cannot be read, and so on, fail the run as config (setupClass); the server goes on.
func (k *sourceKit) beginRun(ctx context.Context, obs ingest.Observer) (*sourceRun, error) {
	r, err := k.readDefinitions(ctx)
	if err != nil {
		return nil, err
	}
	if k.keep != nil {
		r.release = k.keep(r.bundle)
	}
	if r.dialer, err = k.dialer(ctx); err != nil {
		r.letGo()
		return nil, err
	}
	if r.secrets, err = openSecretStore(k.w, k.loc, secretServe); err != nil {
		r.letGo()
		return nil, configFailure(err)
	}
	if obs == nil {
		obs = k.observer()
	}
	r.kit, r.observer, r.readers = k, obs, map[string]ingest.PageReader{}
	return r, nil
}

// letGo lets go of the bundle the server keeps for the run.
func (r *sourceRun) letGo() {
	if r.release != nil {
		r.release()
	}
}

// readDefinitions takes the bundle of the definitions of a run (sourceKit.take): its plans, model, set number and effective hash. The
// head of the definition store is read without a lock and compiled once, where the bundle is put together (heldReader), and not again
// for the run (ADR-0156). A store that holds no source, and one that cannot be put together, fail the run as config.
func (k *sourceKit) readDefinitions(ctx context.Context) (*sourceRun, error) {
	dir := k.loc.dataDir
	if !definitionsExist(dir) {
		return nil, configFailure(noSources(dir))
	}
	b, err := k.bundleOfRun(ctx)
	var he *heldError
	if errors.As(err, &he) {
		err = he.runCause() // a run says what is wrong in the words of the definitions, as it always did (the start words it with the way out)
	}
	if err != nil {
		return nil, configFailure(err)
	}
	if len(b.sources) == 0 {
		return nil, configFailure(noSources(dir))
	}
	// the plans of one source are put into one (a mapping may read the datasets of several sources, ADR-0205)
	plans, err := ingest.MergePlansBySource(b.reg, b.plans)
	if err != nil {
		return nil, configFailure(err)
	}
	return &sourceRun{plans: plans, sources: b.sources, registry: b.reg, setNo: b.setNo, setHash: b.setHash, bundle: b, bring: k.bring}, nil
}

// bundleOfRun is the bundle a run takes: the server's (take), or the head of the folder put together for the run alone.
func (k *sourceKit) bundleOfRun(ctx context.Context) (*held, error) {
	if k.take != nil {
		return k.take(ctx)
	}
	return heldReader{dir: k.loc.dataDir, d: k.w.deps}.read(ctx)
}

// DefinitionsOf is the definition set of a run the kit began (ingestsvc.HeldSources).
func (k *sourceKit) DefinitionsOf(setup ingestsvc.Setup) ingestsvc.Definitions {
	r, ok := setup.(*sourceRun)
	if !ok {
		return ingestsvc.Definitions{}
	}
	return ingestsvc.Definitions{No: r.setNo, Hash: r.setHash}
}

// HeldSet is the definition set the server holds now, put together as the setup of a run puts it, and no run opened (ingestsvc.HeldSetReader).
func (k *sourceKit) HeldSet(ctx context.Context) (ingestsvc.Definitions, error) {
	r, err := k.readDefinitions(ctx)
	if err != nil {
		return ingestsvc.Definitions{}, err
	}
	return ingestsvc.Definitions{No: r.setNo, Hash: r.setHash}, nil
}

// Bring brings a KG to the definition set of a run the kit began (ingestsvc.HeldSources); a kit without a PostgreSQL store brings
// nothing.
func (k *sourceKit) Bring(ctx context.Context, setup ingestsvc.Setup, kg graph.KGID) error {
	r, ok := setup.(*sourceRun)
	if !ok || r.bring == nil {
		return nil
	}
	return r.bring(ctx, r.bundle, kg)
}

func noSources(dir string) error {
	return &noSourcesError{kernel.Errorf(kernel.CodeNotFound, "the definition store of %s holds no source; import one with praxium ingest import", dir)}
}

// noSourcesError is a definition store that holds no source, which a run cannot start from and a read of the sources answers with none.
type noSourcesError struct{ err error }

func (e *noSourcesError) Error() string { return e.err.Error() }
func (e *noSourcesError) Unwrap() error { return e.err }

// Close lets go of what the run opened, and of the bundle the server kept for it.
func (r *sourceRun) Close() error {
	r.letGo()
	return r.secrets.Close()
}

// reader is the reader of a source for this run. It is made the first time and the same one is given again, because a
// reader holds what the run has spent against the limits of the whole run (ADR-0111); the next run makes its own.
func (r *sourceRun) reader(sourceID string) (ingest.PageReader, error) {
	if rd, ok := r.readers[sourceID]; ok {
		return rd, nil
	}
	src, ok := r.sources[sourceID]
	if !ok {
		return nil, configFailure(kernel.Errorf(kernel.CodeNotFound, "the definitions D-%d have no source %s; import it with praxium ingest import", r.setNo, sourceID))
	}
	rd, err := r.newReader(src)
	if err != nil {
		return nil, configFailure(err)
	}
	r.readers[sourceID] = rd
	return rd, nil
}

// newReader makes the reader of the source's adapter. A source that signs in with a secret has the master key checked
// first, so that a key that is not there, or is not the one the secrets were sealed by, is told before anything is read.
func (r *sourceRun) newReader(src ingest.Source) (ingest.PageReader, error) {
	open, ok := readerOpeners[src.Adapter]
	if !ok {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "source %s is of the adapter %q, which this build does not have", src.ID, src.Adapter)
	}
	if usesSecret(src) {
		if _, err := r.secrets.keys.MasterKey(); err != nil {
			return nil, err
		}
	}
	opener := secrets.Opener(auditedOpener{inner: r.secrets.svc.Opener(), log: r.kit.log, actor: r.actor(), audit: r.kit.audit, clock: r.kit.w.clock})
	return open(src, readerDeps{opener: opener, dialer: r.dialer, observer: r.observer, clock: r.kit.w.clock, rng: r.kit.rng, inbox: r.kit.inbox, gates: r.kit.hostGates()})
}

// readerDeps are what the reader of a source is opened with: the port that opens its secrets, the dialer of the egress policy, and the input folder.
// An adapter takes of them what it reads by.
type readerDeps struct {
	opener   secrets.Opener
	dialer   *egress.Dialer
	observer ingest.Observer
	clock    kernel.Clock
	rng      kernel.Rng
	inbox    *inboxFolder
	gates    *httpsource.HostGates
}

// readerOpeners are the adapters of this assembly, by the name of their kind and the function that opens the reader of a source of it (REQ-486): the
// one place that knows which connector reads which kind. The service of the runs and REST know no connector (the boundary is kept by a structure test),
// and a kind that is here and is not told by ingestsvc.Adapters, or the other way round, is a test failure.
var readerOpeners = map[string]func(src ingest.Source, d readerDeps) (ingest.PageReader, error){
	ingest.AdapterFile: func(src ingest.Source, d readerDeps) (ingest.PageReader, error) {
		if d.inbox == nil {
			return nil, kernel.Errorf(codeSourceNotOnServer, "source %s reads files (adapter file), and the server has no input folder: start it with -source-inbox <folder>, or read the source with praxium ingest run", src.ID)
		}
		var files map[string]string
		if src.Connection != nil {
			files = src.Connection.Files
		}
		return filesource.PageSource{Open: d.inbox.Open, Files: files}, nil
	},
	ingest.AdapterHTTP: func(src ingest.Source, d readerDeps) (ingest.PageReader, error) {
		return httpsource.New(httpsource.Config{Source: src, Secrets: d.opener, Connect: httpsource.ViaDialer(d.dialer), Clock: d.clock, Rng: d.rng, Observer: d.observer, Gates: d.gates})
	},
	ingest.AdapterPostgres: func(src ingest.Source, d readerDeps) (ingest.PageReader, error) {
		return pgsource.New(pgsource.Config{Source: src, Secrets: d.opener, Dialer: d.dialer, Observer: d.observer, Clock: d.clock})
	},
	// a source of the kafka adapter has no run: the server reads its topics all the time (ADR-0231), so there is no reader of pages to give
	ingest.AdapterKafka: func(src ingest.Source, d readerDeps) (ingest.PageReader, error) {
		return nil, kernel.Errorf(ingestsvc.CodeSourceStreamOnly, "source %s is of the kafka adapter: the server reads its topics all the time, and a run reads nothing of it", src.ID)
	},
}

// usesSecret says whether the source names a secret: the account of a database, or the credential of an HTTP sign-in.
func usesSecret(src ingest.Source) bool {
	c := src.Connection
	if c == nil {
		return false
	}
	return c.Credential != nil || (c.Auth != nil && c.Auth.Credential != nil)
}

// filePages is the file adapter of the new flow over the -input files of `praxium ingest run` (ADR-0139). It is the reading of
// sources of the command line, so it is here with the reading of the sources of a server; it opens files and no secret.
func filePages(open filesource.Opener, inputs inputList) ingest.PageReader {
	return filesource.PageSource{Open: open, Files: inputs}
}

// actor is who the secrets this run opens are used for in the audit log.
func (r *sourceRun) actor() string {
	if r.who != "" {
		return r.who
	}
	return "server"
}

// forPerson takes what a call of a person reads a source by (a check or an introspection): the egress policy and the secrets of a run, with
// nothing of the definitions, which the call brings itself. It is here with beginRun so that the decryption of a secret is reached from
// the reading of sources only (REQ-442).
func (k *sourceKit) forPerson(ctx context.Context, who string) (*sourceRun, error) {
	r := &sourceRun{kit: k, readers: map[string]ingest.PageReader{}, who: who}
	var err error
	if r.dialer, err = k.dialer(ctx); err != nil {
		return nil, err
	}
	if r.secrets, err = openSecretStore(k.w, k.loc, secretServe); err != nil {
		return nil, configFailure(err)
	}
	return r, nil
}

// auditedOpener is the port that opens secrets with one line of the audit log for each use of a value (REQ-497): who the use is for (the
// source), to which address, for what and which version. It names the secret and holds no value. A refused open is a line too, since a
// source that tries to use what it may not is what an audit looks for.
type auditedOpener struct {
	inner secrets.Opener
	log   *slog.Logger
	// actor is who asked for the use: the person of a check or a sample, or the server for a run.
	actor string
	// audit is the durable record (nil: only the log); clock gives the time of a line.
	audit access.AuditLog
	clock kernel.Clock
}

var _ secrets.Opener = auditedOpener{}

func (o auditedOpener) Open(ctx context.Context, id string, use secrets.Use) (*secrets.Opened, error) {
	opened, err := o.inner.Open(ctx, id, use)
	attrs := []any{"audit", true, "event", secrets.EventSecretOpened, "actor", o.actor, "secret_id", id, "source_id", use.SourceID, "host", use.Host, "port", use.Port,
		"purpose", string(use.Purpose)}
	if err != nil {
		if o.log != nil {
			o.log.Warn("audit", append(attrs, "outcome", "refused", "code", string(kernel.CodeOf(err)))...)
		}
		// A refusal is a line of the record too; it fails nothing more, the open is refused already.
		_ = o.record(ctx, id, use, access.OutcomeRefused, string(kernel.CodeOf(err)), 0)
		return opened, err
	}
	if o.log != nil {
		o.log.Info("audit", append(attrs, "outcome", "opened", "version", opened.Version())...)
	}
	// A value that was opened and not written to the record is not given out: the use is closed and refused (ADR-0194 7, REQ-212).
	if rerr := o.record(ctx, id, use, access.OutcomeAllowed, "", opened.Version()); rerr != nil {
		opened.Close()
		return nil, kernel.Wrap(kernel.CodeInternal, rerr, "the use of a secret could not be written to the audit record, so the secret was not given out")
	}
	return opened, nil
}

// record writes the line of one use: who, which secret, which source, which address and for what, never a value.
func (o auditedOpener) record(ctx context.Context, id string, use secrets.Use, outcome, code string, version int) error {
	if o.audit == nil {
		return nil
	}
	detail := map[string]any{"source_id": use.SourceID, "host": use.Host, "port": use.Port, "purpose": string(use.Purpose)}
	if version > 0 {
		detail["version"] = version
	}
	if code != "" {
		detail["code"] = code
	}
	at := kernel.SystemClock{}.Now()
	if o.clock != nil {
		at = o.clock.Now()
	}
	kind := ""
	if o.actor != "" && o.actor != "server" {
		kind = string(access.SubjectPerson)
	}
	return o.audit.Append(ctx, access.AuditEntry{At: at, Actor: o.actor, ActorKind: kind, Action: access.ActionSecretOpened, TargetKind: "secret", TargetID: id,
		Outcome: outcome, Detail: detail})
}

// openGraphStoreLogin opens the secret of a graph store (ADR-0173) for the one connection of a copy of a KG, as a run opens the secret of a
// source: the secret store as it is now, the master key, and the same checks of the scope (it has to hold the id of the store) and of the
// allowed addresses (the address of the store). It is here, with the reading of sources, because this file is the one place of the program that
// reaches the decryption of a secret (REQ-710). The user and the password go to the connection and nowhere else.
func openGraphStoreLogin(ctx context.Context, w wiring, loc secretLocation, s graph.GraphStore, audit access.AuditLog) (user, password string, err error) {
	if loc.dataDir == "" {
		return "", "", kernel.Errorf(falkorsink.CodeConfig, "the graph store %q has a password in a secret: start the server with -store-data-dir, where the secrets are", s.ID)
	}
	sec, err := openSecretStore(w, loc, secretServe)
	if err != nil {
		return "", "", kernel.Wrap(falkorsink.CodeConfig, err, "cannot open the secret store for the graph store "+s.ID)
	}
	defer func() { _ = sec.Close() }()
	if _, err := sec.keys.MasterKey(); err != nil {
		return "", "", kernel.Wrap(falkorsink.CodeConfig, err, "cannot read the master key of the secret store for the graph store "+s.ID)
	}
	host, portText, _ := net.SplitHostPort(s.Addr)
	port, _ := strconv.Atoi(portText)
	opened, err := auditedOpener{inner: sec.svc.Opener(), actor: "server", audit: audit, clock: w.clock}.Open(ctx, s.PasswordSecret, secrets.Use{SourceID: s.ID, Host: host, Port: port, Purpose: secrets.PurposeRun})
	if err != nil {
		return "", "", kernel.Wrap(falkorsink.CodeConfig, err, fmt.Sprintf("cannot open the secret %q for the graph store %q: its scope has to hold %q and its allowed addresses %s",
			s.PasswordSecret, s.ID, s.ID, s.Addr))
	}
	defer opened.Close()
	if v, ok := opened.Value("username"); ok {
		user = v.Reveal()
	}
	if v, ok := opened.Value("password"); ok {
		password = v.Reveal()
	}
	return user, password, nil
}

// credentialReader is the reader of a source of the command line that is not a file source (REQ-441, ADR-0200): `praxium ingest run` of an http or
// postgres source with no secret store. The values of its -credential files are put in a store of the memory that lives as long as the command, each
// secret for this source and its own address only, and the source is read as a run of a server reads it, on the same egress policy (the address of the
// PostgreSQL of -store-dsn-file is the product's own and no source may reach it). Nothing is written to disk, and the values go to the opener and nowhere
// else.
func credentialReader(ctx context.Context, f ingestFlags, src ingest.Source, w wiring) (ingest.PageReader, error) {
	creds, err := f.credentials.read(src)
	if err != nil {
		return nil, err
	}
	svc, err := secrets.New(secrets.Config{Store: secrets.NewMemoryStore(), Keys: secrets.StaticKey(secrets.GenerateMasterKey(productBytes())), Clock: w.clock, Bytes: productBytes()})
	if err != nil {
		return nil, err
	}
	at := targetOf(src, false)
	host, err := secrets.NormalizeHost(at.Host)
	if err != nil {
		return nil, kernel.Wrap(kernel.CodeInvalidValue, err, "the address of source "+src.ID)
	}
	for _, c := range creds {
		if _, err := svc.Create(ctx, secrets.CreateInput{ID: c.id, Kind: c.kind, Fields: c.fields, Scope: []string{src.ID},
			AllowedHosts: []secrets.Address{{Host: host, Port: at.Port}}}); err != nil {
			return nil, err
		}
	}
	plain, deny, err := f.ranges.ranges()
	if err != nil {
		return nil, err
	}
	own, err := ownDatabase(pgLink{dsnFile: f.dsnFile}, w)
	if err != nil {
		return nil, err
	}
	kit := &sourceKit{w: w, plain: plain, deny: deny, ownDB: own, resolve: systemLookup, rng: kernel.NewSystemRng()}
	dialer, err := kit.dialer(ctx)
	if err != nil {
		return nil, err
	}
	return readerOpeners[src.Adapter](src, readerDeps{opener: svc.Opener(), dialer: dialer, clock: w.clock, rng: kit.rng})
}

// openRouteSecret opens the secret that signs the messages of a route the way a graph store opens its password (openGraphStoreLogin): the secret store as it is
// now, the master key, and the checks of its scope (it holds the routing key) and its allowed addresses (the address of the webhook); the open is in the
// audit record. It gives the token.
func openRouteSecret(ctx context.Context, kit *sourceKit, r routeEntry) ([]byte, error) {
	if kit.loc.dataDir == "" {
		return nil, errors.New("the route has a secret: start the server with -store-data-dir, where the secrets are")
	}
	sec, err := openSecretStore(kit.w, kit.loc, secretServe)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sec.Close() }()
	if _, err := sec.keys.MasterKey(); err != nil {
		return nil, err
	}
	u, _ := url.Parse(r.URL)
	port := 443
	if u.Scheme == "http" {
		port = 80
	}
	if p := u.Port(); p != "" {
		port, _ = strconv.Atoi(p)
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	}
	opened, err := auditedOpener{inner: sec.svc.Opener(), actor: "server", audit: kit.audit, clock: kit.w.clock}.Open(ctx, r.Secret, secrets.Use{SourceID: r.Route, Host: host, Port: port, Purpose: secrets.PurposeRun})
	if err != nil {
		return nil, fmt.Errorf("cannot open the secret %q for the route %q: its scope has to hold %q and its allowed addresses the address of the webhook", r.Secret, r.Route, r.Route)
	}
	defer opened.Close()
	v, ok := opened.Value("token")
	if !ok || v.Reveal() == "" {
		return nil, fmt.Errorf("the secret %q has no token", r.Secret)
	}
	return []byte(v.Reveal()), nil
}

// kafkaOpener opens the secrets of a Kafka source: the store is opened for each open, so that a secret that was put in, or replaced, since the consumer started is the
// one it gets, and the open is a line of the audit record like the open of a run (REQ-497).
type kafkaOpener struct{ k *sourceKit }

func (o kafkaOpener) Open(ctx context.Context, id string, use secrets.Use) (*secrets.Opened, error) {
	st, err := openSecretStore(o.k.w, o.k.loc, secretServe)
	if err != nil {
		return nil, err
	}
	defer func() { _ = st.Close() }()
	if _, err := st.keys.MasterKey(); err != nil {
		return nil, err
	}
	return auditedOpener{inner: st.svc.Opener(), log: o.k.log, actor: "server", audit: o.k.audit, clock: o.k.w.clock}.Open(ctx, id, use)
}
