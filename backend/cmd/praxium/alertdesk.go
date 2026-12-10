package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/pgalert"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The alerts of the server (ADR-0216): the engine reads the transitions of the health that the observability keeps, from a cursor kept in the database, and
// makes issues; what it makes is told to the stream of events and handed over to the routes by webhook; a heartbeat goes to every route. The routes are
// a file of the operator (-alert-routes): a routing key, the address of the webhook and, when it is signed, the id of a secret of the secret store. The
// address leaves through the egress policy of the sources, the secret is opened as the secret of a source is, and every open is in the audit record.

// maxRouteFile is the most a file of routes may be.
const maxRouteFile = 64 << 10

// routeEntry is a route of the file.
type routeEntry struct {
	Route string `json:"route"`
	URL   string `json:"url"`
	// Secret is the id of a secret of the kind token whose scope holds the routing key and whose allowed addresses hold the address of the webhook; the
	// body is signed with it. Without it the message is not signed.
	Secret string `json:"secret,omitempty"`
}

// routeBook is the routes of the file by routing key.
type routeBook struct {
	by    map[string]routeEntry
	names []string
}

var _ alert.Routes = (*routeBook)(nil)

// loadRouteBook reads the file of the routes. An empty name is no routes. The file is read as it is at the start: a change of it is made by a restart.
func loadRouteBook(path string) (*routeBook, error) {
	b := &routeBook{by: map[string]routeEntry{}}
	if path == "" {
		return b, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "-alert-routes: %s", errText(err))
	}
	if len(data) > maxRouteFile {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "-alert-routes: the file is more than %d bytes", maxRouteFile)
	}
	var doc struct {
		Routes []routeEntry `json:"routes"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "-alert-routes: the file is not a list of routes: %s", err.Error())
	}
	for i, r := range doc.Routes {
		if err := r.check(); err != nil {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "-alert-routes: route %d: %s", i+1, err.Error())
		}
		if _, dup := b.by[r.Route]; dup {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "-alert-routes: the route %q is there twice", r.Route)
		}
		b.by[r.Route] = r
		b.names = append(b.names, r.Route)
	}
	sort.Strings(b.names)
	return b, nil
}

// check judges a route: a routing key (never the name of a person), an address of http or https that names a host and holds no user, no query and no fragment
// (a token in an address would be in the file: the secret store is where it goes), and the id of a secret when there is one.
func (r routeEntry) check() error {
	if !alert.ValidRoute(r.Route) {
		return fmt.Errorf("%q is not a routing key: a lowercase name of letters, digits, _ and -", r.Route)
	}
	u, err := url.Parse(r.URL)
	switch {
	case err != nil || u.Host == "" || u.Hostname() == "":
		return errors.New("the address of the webhook is not an address of http or https that names a host")
	case u.Scheme != "http" && u.Scheme != "https":
		return errors.New("the address of the webhook is http or https")
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return errors.New("the address of the webhook holds no user, no query and no fragment: a secret goes in the secret store (secret)")
	}
	if r.Secret != "" {
		if _, err := kernel.ParseID[struct{}](r.Secret); err != nil {
			return errors.New("secret is the id of a secret of the secret store")
		}
	}
	return nil
}

// Has implements alert.Routes.
func (b *routeBook) Has(route string) bool {
	if b == nil {
		return false
	}
	_, ok := b.by[route]
	return ok
}

// Names implements alert.Routes.
func (b *routeBook) Names() []string {
	if b == nil {
		return nil
	}
	return append([]string(nil), b.names...)
}

// alertRules is alert.RuleSource over the definition items of the folder of the server.
type alertRules struct {
	desk *itemsDesk
	log  *slog.Logger
}

// Defined gives the rules of the items of the kind alert_rule of the head. An item that is not readable is left out and said in the log: the check of a change
// refuses such a document, so it is not there unless the folder was edited by hand.
func (a alertRules) Defined(ctx context.Context) ([]alert.Rule, error) {
	_, items, err := a.desk.head(ctx)
	if err != nil {
		return nil, err
	}
	var out []alert.Rule
	for _, it := range items {
		if it.Kind != definitions.KindAlertRule {
			continue
		}
		rule, problems := alert.ParseRule(it.Body)
		if len(problems) > 0 {
			a.log.Warn("an alert rule of the definitions is not readable and is not used", slog.String("item", it.ItemID), slog.String("problem", problems[0].String()))
			continue
		}
		out = append(out, rule)
	}
	return out, nil
}

// webhookSender is alert.Sender: it hands a message over to the webhook of the route, through the egress policy of the sources (the address of the server and of
// its own database are refused, and so is every address the operator denies). The kit is set when the reading of sources is put together; before that, and on
// a server that does not read sources, nothing leaves.
type webhookSender struct {
	book *routeBook
	log  *slog.Logger
	mu   sync.Mutex
	kit  *sourceKit
}

var _ alert.Sender = (*webhookSender)(nil)

func (w *webhookSender) setKit(k *sourceKit) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.kit = k
}

func (w *webhookSender) theKit() *sourceKit {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.kit
}

// sendTimeout is how long one try of a hand-over may take.
const sendTimeout = 15 * time.Second

// Send implements alert.Sender.
func (w *webhookSender) Send(ctx context.Context, m alert.Message) *alert.SendError {
	route, ok := w.book.by[m.Route]
	kit := w.theKit()
	if !ok || kit == nil {
		return &alert.SendError{Code: alert.CodeNoRoute}
	}
	var key []byte
	if route.Secret != "" {
		var err error
		if key, err = openRouteSecret(ctx, kit, route); err != nil {
			w.log.Warn("the secret of an alert route could not be opened", slog.String("route", route.Route), slog.String("error", err.Error()))
			return &alert.SendError{Code: alert.CodeSecret}
		}
	}
	dialer, err := kit.dialer(ctx)
	if err != nil {
		return &alert.SendError{Code: alert.CodeConnect, Retryable: true}
	}
	client, err := egress.NewClient(dialer, egress.ClientOptions{Timeout: sendTimeout})
	if err != nil {
		return &alert.SendError{Code: alert.CodeConnect}
	}
	defer client.CloseIdleConnections()
	now := kit.w.clock.Now().UTC()
	header := map[string][]string{
		"Content-Type":      {"application/json"},
		"Idempotency-Key":   {m.Key},
		"Webhook-Id":        {m.Key},
		"Webhook-Timestamp": {strconv.FormatInt(now.Unix(), 10)},
		"X-Praxium-Event":   {m.Event},
		"X-Praxium-Route":   {m.Route},
		"X-Praxium-Attempt": {strconv.Itoa(m.Attempt)},
	}
	if key != nil {
		header["Webhook-Signature"] = []string{signWebhook(key, m.Key, now.Unix(), m.Body)}
	}
	resp, err := client.Do(ctx, egress.Request{Method: "POST", URL: route.URL, Header: header, Body: bytes.NewReader(m.Body), Identity: true})
	if err != nil {
		return sendErrorOf(err)
	}
	_ = resp.Body.Close()
	switch {
	case resp.Status >= 200 && resp.Status < 300:
		return nil
	case resp.Status == 408 || resp.Status == 429 || resp.Status >= 500:
		return &alert.SendError{Code: alert.CodeServer, Retryable: true}
	}
	return &alert.SendError{Code: alert.CodeRefused}
}

// signWebhook is the signature of a message, in the form the webhooks the product receives are signed in: v1, then the base64 of the HMAC-SHA256 of
// "<id>.<unix time>.<body>" under the key. The receiver checks it and the time, and drops a message whose id it has seen.
func signWebhook(key []byte, id string, at int64, body []byte) string {
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s.%d.", id, at)
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// sendErrorOf is the code of a failure of the connection: a time that ran out and a connection that broke may pass, a refusal of the policy does not.
func sendErrorOf(err error) *alert.SendError {
	var ee *egress.Error
	if errors.As(err, &ee) {
		switch ee.Kind {
		case egress.KindTimeout:
			return &alert.SendError{Code: alert.CodeTimeout, Retryable: true}
		case egress.KindConnect, egress.KindResolve, egress.KindCanceled:
			return &alert.SendError{Code: alert.CodeConnect, Retryable: ee.Temporary() || ee.Kind != egress.KindResolve}
		}
		return &alert.SendError{Code: alert.CodeRefused}
	}
	return &alert.SendError{Code: alert.CodeConnect, Retryable: true}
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

// eventNotices turns what the alerts tell into events of the log (ADR-0184): the three kinds of the issues. An event the log refuses is said in the log of the
// server and does not stop the alerts.
type eventNotices struct {
	log *events.Log
	lg  *slog.Logger
}

var _ alert.Publisher = eventNotices{}

// Publish implements alert.Publisher.
func (e eventNotices) Publish(n alert.Notice) {
	kind := map[string]string{alert.EventOpened: events.KindIssueOpened, alert.EventRecurred: events.KindIssueRecurred, alert.EventResolved: events.KindIssueResolved}[n.Event]
	if kind == "" || e.log == nil {
		return
	}
	data := map[string]any{"issue_id": n.IssueID, "recurrence": n.Recurrence, "kg": n.KG, "severity": n.Severity, "rule_id": n.RuleID, "route": n.Route,
		"root_kind": n.RootKind, "delivery": n.Delivery}
	if events.ValidRef(n.RootID) {
		data["root_id"] = n.RootID
	}
	if _, err := e.log.Append(kind, events.Resource{Type: "alerts", ID: n.IssueID}, n.KG, data); err != nil {
		e.lg.Warn("an event of an alert could not be made", slog.String("issue_id", n.IssueID), slog.String("error", err.Error()))
	}
}

// alertDesk is the alerts the server runs: the service, and the worker that does the work.
type alertDesk struct {
	svc    *alert.Service
	sender *webhookSender
	base   context.Context
	once   sync.Once
	mu     sync.Mutex
	done   chan struct{}
	cancel context.CancelFunc
}

// service is the alerts service, or nil for a server that has none (never a typed nil in an interface or a field that is tested against nil).
func (a *alertDesk) service() *alert.Service {
	if a == nil {
		return nil
	}
	return a.svc
}

// attach gives the sender what it leaves by: the egress and the secrets of the reading of sources.
func (a *alertDesk) attach(kit *sourceKit) {
	if a != nil && kit != nil {
		a.sender.setKit(kit)
	}
}

// newAlertDesk makes the alerts over the store of the health, and starts the worker. The pool is the one of the observability (PostgreSQL), or none for the
// servers that keep nothing across a restart. The function it gives stops the worker.
func newAlertDesk(ctx context.Context, p serverPlan, pool *pgconn.Pool, health observe.Store, defs *itemsDesk, d wiring, on servedStore) (*alertDesk, error) {
	book, err := loadRouteBook(p.opts.sources.alertRoutes)
	if err != nil {
		return nil, err
	}
	if len(book.names) > 0 && !p.opts.sources.enabled {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "-alert-routes needs -source-ingestion: the webhooks leave through the egress policy and the secrets of the reading of sources")
	}
	var st alert.Store = alert.NewMem()
	if pool != nil {
		st = pgalert.New(pool)
	}
	ad := &alertDesk{sender: &webhookSender{book: book, log: on.log}}
	cfg := alert.Config{Store: st, Health: health, Routes: book, Sender: ad.sender, Publisher: eventNotices{log: on.events, lg: on.log}, Clock: d.clock, Log: on.log, BeatEvery: p.opts.sources.alertBeat}
	if defs != nil {
		cfg.Rules = alertRules{desk: defs, log: on.log}
	}
	ad.svc = alert.New(cfg)
	ad.base = ctx
	return ad, nil
}

// start begins the work. It is called once the reading of sources is put together, so that the first heartbeat has the egress and the secrets to go out by
// and is not lost.
func (a *alertDesk) start() {
	if a == nil {
		return
	}
	a.once.Do(func() {
		runCtx, cancel := context.WithCancel(a.base)
		done := make(chan struct{})
		a.mu.Lock()
		a.cancel, a.done = cancel, done
		a.mu.Unlock()
		go func() {
			defer close(done)
			a.svc.Run(runCtx)
		}()
	})
}

// stop ends the worker, if it began, and waits for it.
func (a *alertDesk) stop() {
	if a == nil {
		return
	}
	a.once.Do(func() {}) // a desk that did not begin does not begin now
	a.mu.Lock()
	cancel, done := a.cancel, a.done
	a.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}
