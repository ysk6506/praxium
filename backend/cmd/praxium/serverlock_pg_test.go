package main

import (
	"bytes"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// lockServer is a server of the tests of the lock of the server (ADR-0212): done gives its exit code once it ends.
type lockServer struct {
	addr string
	done chan int
	stop func()
	logs func() string
}

// lockServe starts `api serve` on the database of the connection string file with the times of the lock given, and waits until it listens or
// ends. addr is empty when it ended instead.
func lockServe(t *testing.T, dsnFile string, lock pgconn.ServerLockOptions, extra ...string) (*lockServer, int) {
	t.Helper()
	d, listeners, cancel := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
	files := d.env.ReadFile
	d.env.ReadFile = func(path string) ([]byte, error) {
		if data, err := files(path); err == nil {
			return data, nil
		}
		return os.ReadFile(path)
	}
	d.serverLock = lock
	errFile, errText := logFile(t)
	s := &lockServer{done: make(chan int, 1), logs: errText}
	args := []string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token", "-dev-roles", "viewer",
		"-store", "postgres", "-store-dsn-file", dsnFile}
	args = append(args, extra...)
	go func() { s.done <- execute(args, &bytes.Buffer{}, errFile, d) }()
	stopped := false
	s.stop = func() {
		if !stopped {
			stopped = true
			cancel()
			if code, ok := <-s.done; ok {
				s.done <- code
			}
		}
	}
	t.Cleanup(s.stop)
	var ln net.Listener
	select {
	case ln = <-listeners:
		s.addr = ln.Addr().String()
		return s, -1
	case code := <-s.done:
		s.done <- code
		return s, code
	case <-time.After(60 * time.Second):
		t.Fatalf("the server neither listened nor ended: %s", errText())
	}
	return s, -1
}

// [REQ-1190]
func TestASecondServerOnTheSameDatabaseIsRefusedWithTheReasonAndTheWayOut(t *testing.T) {
	pgconn.TestInParallel(t)
	dsn := dsnFile(t, pgconn.NewMigratedTestDatabase(t))
	first, code := lockServe(t, dsn, pgconn.ServerLockOptions{})
	if code != -1 {
		t.Fatalf("the first server ended with %d: %s", code, first.logs())
	}
	second, code := lockServe(t, dsn, pgconn.ServerLockOptions{Wait: -1})
	if code != exitFailure {
		t.Fatalf("the second server: %d %q", code, second.logs())
	}
	logs := second.logs()
	for _, want := range []string{"another server is running on this database", "stop the other server", "replicas 1"} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log of the refusal lacks %q: %s", want, logs)
		}
	}
	// once the first server ends, the lock is free
	first.stop()
	third, code := lockServe(t, dsn, pgconn.ServerLockOptions{Wait: -1})
	if code != -1 {
		t.Fatalf("a server after the first ended: %d %s", code, third.logs())
	}
}

// [REQ-1190]
func TestANewServerOfARollingRestartWaitsForTheOldOneToEnd(t *testing.T) {
	pgconn.TestInParallel(t)
	dsn := dsnFile(t, pgconn.NewMigratedTestDatabase(t))
	old, code := lockServe(t, dsn, pgconn.ServerLockOptions{})
	if code != -1 {
		t.Fatalf("the old server ended with %d: %s", code, old.logs())
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		old.stop()
	}()
	fresh, code := lockServe(t, dsn, pgconn.ServerLockOptions{Wait: 30 * time.Second, Retry: 50 * time.Millisecond})
	if code != -1 {
		t.Fatalf("the new server did not wait: %d %s", code, fresh.logs())
	}
}

// dbConnections reads the two numbers a server says about its connections from the line it logs when it listens; the line follows the
// moment the listener is given, so it is waited for.
func dbConnections(t *testing.T, logs func() string) (sets, most int) {
	t.Helper()
	re := regexp.MustCompile(`"db_pool_sets":(\d+),"db_connections_max":(\d+)`)
	var m []string
	for i := 0; i < 500 && m == nil; i++ {
		if m = re.FindStringSubmatch(logs()); m == nil {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if m == nil {
		t.Fatalf("the server did not say its connections: %s", logs())
	}
	sets, _ = strconv.Atoi(m[1])
	most, _ = strconv.Atoi(m[2])
	return sets, most
}

// [REQ-1195]
// A server holds the connections of all its parts to one budget (-db-max-connections, 40 by default), the lock of the server included, and says how many sets
// of pools it opened, the most they may hold and how the budget was divided (ADR-0212). The numbers are counted as the sets are opened, not worked out from
// the flags. A server that cannot fit its parts in the budget does not start.
func TestAServerHoldsItsConnectionsToOneBudgetAndSaysHowItDividedThem(t *testing.T) {
	pgconn.TestInParallel(t)
	plain, code := lockServe(t, dsnFile(t, pgconn.NewMigratedTestDatabase(t)), pgconn.ServerLockOptions{})
	if code != -1 {
		t.Fatalf("the server ended with %d: %s", code, plain.logs())
	}
	if sets, most := dbConnections(t, plain.logs); sets != 3 || most != DefaultDBConnections {
		t.Errorf("a server without -source-ingestion: %d sets, at most %d connections, the budget is %d", sets, most, DefaultDBConnections)
	}
	if logs := plain.logs(); !strings.Contains(logs, `"db_connections_budget":40`) || !strings.Contains(logs, `"db_connections_by_part":"store=`) {
		t.Errorf("the server does not say its budget and the shares of the parts: %s", logs)
	}

	r := srkNewRig(t)
	r.srkDefine(srkHTTPSource("src_api", "http://example.test:9/v1", "sec_api"), "src_api")
	r.srkPutToken("sec_api", "src_api", "example.test:9", srkTok1)
	s := gsdServe(t, pgstore.NewTestDatabase(t), "-store-data-dir", r.e.dataDir, "-source-ingestion", "-secrets-key-file", r.keyFile, "-instance-name", "praxium-0")
	if sets, most := dbConnections(t, s.errs); sets != 4 || most != DefaultDBConnections {
		t.Errorf("a server with -source-ingestion: %d sets, at most %d connections, the budget is %d", sets, most, DefaultDBConnections)
	}
	s = gsdServe(t, pgstore.NewTestDatabase(t), "-store-data-dir", r.e.dataDir, "-source-ingestion", "-secrets-key-file", r.keyFile, "-instance-name", "praxium-0",
		"-db-max-connections", "64", "-store-write-conns", "4", "-store-read-conns", "3", "-store-query-conns", "2")
	if sets, most := dbConnections(t, s.errs); sets != 4 || most != 4*(4+3+2)+1+1 { // the store of the KGs has the connection of the audit record besides (ADR-0220)
		t.Errorf("a server with -source-ingestion and its own sizes: %d sets, at most %d connections", sets, most)
	}

	// a budget the parts cannot live in is refused at the start, with the number they need
	small, code := lockServe(t, dsnFile(t, pgconn.NewMigratedTestDatabase(t)), pgconn.ServerLockOptions{}, "-db-max-connections", "10")
	if code != exitFailure || !strings.Contains(small.logs(), "-db-max-connections 10 is too small") {
		t.Errorf("a budget of 10: %d %s", code, small.logs())
	}
}
