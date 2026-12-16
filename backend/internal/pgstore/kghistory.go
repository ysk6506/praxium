package pgstore

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// What the history keeps (ADR-0240): the floor under which the retention has deleted the history and the records of change, and the errors and the answers that
// say it. The floor of the history is the history_floor of the head (ADR-0089 decision 32); the floor of the light changes and when the change of the history floor
// was applied are in kg_maintenance, which a KG that has deleted nothing has no row of.

var _ graph.Bounds = (*Store)(nil)

// maintenanceOf reads the row of kg_maintenance of a KG: the floor of the light changes and the time of the history floor; a KG with no row has no floor of the
// light changes (0) and no time.
func maintenanceOf(ctx context.Context, tx *sql.Tx, a *kgAccess) (light int64, at time.Time, err error) {
	var floorAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT light_floor, history_floor_at FROM kg_maintenance WHERE kg_id = $1`, a.id.String()).Scan(&light, &floorAt)
	if isNoRows(err) {
		return 0, time.Time{}, nil
	}
	if err != nil {
		return 0, time.Time{}, dbErr(err, "read what the retention did")
	}
	return light, floorAt.Time, nil
}

// kgFloor refuses a read under the floor of the history: what is under it is not kept. asked is what the caller asked for, a change number or a version id.
func kgFloor(ctx context.Context, tx *sql.Tx, a *kgAccess, cur kgHeadRow, seq int64, asked string) error {
	if seq >= cur.floor {
		return nil
	}
	_, at, err := maintenanceOf(ctx, tx, a)
	if err != nil {
		return err
	}
	return graph.NewHistoryGone(asked, cur.floor, at)
}

// HistoryBounds implements graph.Bounds.
func (s *Store) HistoryBounds(ctx context.Context, kg graph.KGID) (graph.HistoryBounds, error) {
	a, err := s.opened(ctx, kg, forRead)
	if err != nil {
		return graph.HistoryBounds{}, err
	}
	var out graph.HistoryBounds
	err = a.sh.tx(ctx, RoleAPIRead, true, func(tx *sql.Tx) error {
		cur, err := loadKGHeadRaw(ctx, tx, a, false)
		if err != nil {
			return err
		}
		light, at, err := maintenanceOf(ctx, tx, a)
		if err != nil {
			return err
		}
		out = graph.HistoryBounds{Floor: cur.floor, FloorAt: at, FeedFloor: max(cur.floor, light)}
		return nil
	})
	return out, err
}

// feedFloor refuses the read of the records of change after a number that is under the numbers the retention has deleted them up to.
func feedFloor(ctx context.Context, tx *sql.Tx, a *kgAccess, cur kgHeadRow, after int64) error {
	light, at, err := maintenanceOf(ctx, tx, a)
	if err != nil {
		return err
	}
	floor := max(cur.floor, light)
	if after >= floor {
		return nil
	}
	if cur.floor < light {
		at = time.Time{} // the time kept is the time of the history floor, not of this one
	}
	return graph.NewHistoryGone(strconv.FormatInt(after, 10), floor, at)
}

// KGRetention is what the retention of the history has done to one KG, as GET /v1/server-info says it.
type KGRetention struct {
	KG                       graph.KGID
	Name                     string
	HistoryFloor, LightFloor int64
	HistoryFloorAt           time.Time
	LastRunAt, LastOKAt      time.Time
	LastError                string
	Removed                  map[string]int64
	RemovedTotal             int64
}

// Retention reads, for every KG, the floors and what the last round of the retention did. A KG that has had no round has no times.
func (s *Store) Retention(ctx context.Context) ([]KGRetention, error) {
	kgs, err := s.ListKGs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]KGRetention, 0, len(kgs))
	for _, kg := range kgs {
		a, err := s.opened(ctx, kg.ID, forRead)
		if err != nil {
			continue // a KG that cannot be opened is told by the numbers of its schema
		}
		row := KGRetention{KG: kg.ID, Name: kg.Name, Removed: map[string]int64{}}
		err = a.sh.tx(ctx, RoleAPIRead, true, func(tx *sql.Tx) error {
			cur, err := loadKGHeadRaw(ctx, tx, a, false)
			if err != nil {
				return err
			}
			row.HistoryFloor = cur.floor
			var (
				floorAt, started, ok sql.NullTime
				failed               sql.NullString
				removed              []byte
			)
			err = tx.QueryRowContext(ctx, `SELECT light_floor, history_floor_at, last_finished_at, last_ok_at, last_error, removed::text, removed_total
				FROM kg_maintenance WHERE kg_id = $1`, kg.ID.String()).Scan(&row.LightFloor, &floorAt, &started, &ok, &failed, &removed, &row.RemovedTotal)
			if isNoRows(err) {
				return nil
			}
			if err != nil {
				return dbErr(err, "read what the retention did")
			}
			row.HistoryFloorAt, row.LastRunAt, row.LastOKAt, row.LastError = floorAt.Time, started.Time, ok.Time, failed.String
			return unmarshal(removed, &row.Removed)
		})
		if err != nil {
			if kgDeleted(err) {
				continue
			}
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}
