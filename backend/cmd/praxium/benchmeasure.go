package main

import (
	"context"
	"database/sql"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

func mib(b uint64) float64 { return float64(b) / (1 << 20) }

// memorySampler follows the biggest heap this program has while a run goes: the heap in use, every 20 milliseconds.
type memorySampler struct {
	done chan struct{}
	peak uint64
	wg   sync.WaitGroup
}

func startSampling() *memorySampler {
	m := &memorySampler{done: make(chan struct{})}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		var ms runtime.MemStats
		for {
			runtime.ReadMemStats(&ms)
			m.peak = max(m.peak, ms.HeapInuse)
			select {
			case <-m.done:
				return
			case <-t.C:
			}
		}
	}()
	return m
}

func (m *memorySampler) stop() uint64 {
	close(m.done)
	m.wg.Wait()
	return m.peak
}

// resetPeakRSS makes the peak of the resident memory of this process start again (Linux; it does nothing elsewhere), and peakRSS reads it.
func resetPeakRSS() { _ = os.WriteFile("/proc/self/clear_refs", []byte("5"), 0o200) }

func peakRSS() uint64 {
	text, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(text), "\n") {
		if rest, ok := strings.CutPrefix(line, "VmHWM:"); ok {
			if kb, err := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "kB")), 10, 64); err == nil {
				return kb << 10
			}
		}
	}
	return 0
}

// benchDB reads what the database says of itself: its version and settings, its size and how much WAL it wrote.
type benchDB struct {
	pool *pgconn.Pool
}

type benchStats struct {
	ok        bool
	size, wal uint64
}

func openBenchDB(ctx context.Context, dsnFile string, w wiring) (*benchDB, error) {
	dsn, _, err := pgLink{dsnFile: dsnFile}.dsns(w)
	if err != nil {
		return nil, err
	}
	pool, err := pgconn.Open(ctx, pgconn.Config{DSN: dsn})
	if err != nil {
		return nil, err
	}
	return &benchDB{pool: pool}, nil
}

func (b *benchDB) close() { _ = b.pool.Close() }

func (b *benchDB) stats(ctx context.Context) benchStats {
	var s benchStats
	err := b.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		var size, wal sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT pg_database_size(current_database()), pg_wal_lsn_diff(pg_current_wal_lsn(), '0/0')::bigint`).Scan(&size, &wal); err != nil {
			return err
		}
		s.size, s.wal = uint64(size.Int64), uint64(wal.Int64)
		return nil
	})
	s.ok = err == nil
	return s
}

func (b *benchDB) conditions(ctx context.Context, f benchFlags, racks, servers int, w wiring) benchConditions {
	c := benchConditions{Program: "praxium " + version, Go: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), Objects: f.objects,
		Racks: racks, Servers: servers, Links: servers, ChangedPct: f.changed, PageRows: ingest.DefaultPageRows, StartedAt: w.clock.Now().UTC().Format(time.RFC3339),
		Measured: "measured on this machine, with the database server and the settings below",
		NotMeasured: []string{"the time of the questions asked of the KG after the load (REQ-619 gate queries)", "the memory of the database server",
			"the load of a source of a real shape: the records are synthetic, of four columns"}}
	_ = b.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		_ = tx.QueryRowContext(ctx, `SHOW server_version`).Scan(&c.Server)
		c.ServerSet = map[string]string{}
		for _, name := range []string{"shared_buffers", "work_mem", "maintenance_work_mem", "max_wal_size", "synchronous_commit", "max_connections"} {
			var v string
			if err := tx.QueryRowContext(ctx, `SELECT current_setting($1)`, name).Scan(&v); err == nil {
				c.ServerSet[name] = v
			}
		}
		return nil
	})
	return c
}
