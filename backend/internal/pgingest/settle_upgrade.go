package pgingest

import (
	"context"
	"database/sql"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The end of the first computation of an upgraded KG (ADR-0266 decision 6).

// upgradeCountSQL counts what the run told, from the events it computed.
const upgradeCountSQL = "SELECT count(*) FILTER (WHERE event_kind = 'merge' AND cause = 'upgrade'), count(*) FILTER (WHERE event_kind IN ('split', 'scatter') AND cause = 'upgrade'), " +
	"count(*) FILTER (WHERE event_kind = 'merge' AND cause = 'parent_merge') FROM {cevent}"

// upgradeDoneSQL forgets that the KG of the source $1 has to be computed whole for an upgrade.
const upgradeDoneSQL = "DELETE FROM " + tableIdentityUpgrade + " u USING " + pgschema.TableSourceState + " o, " + pgschema.TableSourceState + " s WHERE u.src_no = o.src_no " +
	"AND o.kg_id = s.kg_id AND s.src_no = $1"

// upgraded notes what the upgrade did in the counts of the run and forgets that it was due.
func (r *stlRun) upgraded(ctx context.Context, tx *sql.Tx) error {
	done := &ingest.SettleUpgrade{}
	query := r.upgradeQuery(upgradeCountSQL)
	r.saw(tx, "count the merges of the upgrade", query)
	if err := tx.QueryRowContext(ctx, query).Scan(&done.Merged, &done.Split, &done.Children); err != nil {
		return dbErr(err, "count the merges of the upgrade")
	}
	r.st.Counts.Upgrade = done
	_, err := r.exec(ctx, tx, "note that the KG is computed after the upgrade", upgradeDoneSQL, r.srcNo)
	return err
}

func (r *stlRun) upgradeQuery(query string) string {
	return strings.NewReplacer("{cevent}", r.t(pgschema.TableCalcEvent)).Replace(query)
}

// UpgradePending says whether the KG has still to be computed whole because it was upgraded.
func (s *Store) UpgradePending(ctx context.Context, kg graph.KGID) (bool, error) {
	var pending bool
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, "SELECT true FROM "+pgschema.TableSourceState+" s JOIN "+tableIdentityUpgrade+" u ON u.src_no = s.src_no WHERE s.kg_id = $1 LIMIT 1", kg.String()).Scan(&pending)
		if isNoRows(err) {
			return nil
		}
		return dbErr(err, "see whether the KG is still to be computed after the upgrade")
	})
	return pending, err
}
