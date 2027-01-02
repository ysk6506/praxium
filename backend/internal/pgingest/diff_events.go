package pgingest

import (
	"context"
	"database/sql"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The identity events of a run (ADR-0266 decision 10) are made from the difference and written to calc_event, one for an object; the apply writes each with the chunk
// that has the row of its object. They are made from what the run moves between objects (calc_move):
//   - merge: an object that closes and whose line of the index another has now went into that one;
//   - split: an object that opens or comes back and has lines or records of another was split off it;
//   - an object that closes and goes into no other by a line: when its records went to one object it is told as that one (eventWentSQL), when they went to several
//     each was split off it (eventScatteredSQL);
//   - revive: a closed object that comes back and has no such other, when records moved to it or the history says it went into another: the old id is not followed
//     any more.
// The cause of a merge or a split is what changed, not which run computed it. It is parent_merge for children that go together or apart because their parents do.
// Else it is decision when a decision that changed or was withdrawn since the KG was computed under it reaches one of the two objects (through the merges the history
// has), and, for a merge, when a decision of same joins a key of one and a key of the other or holds the two in one tree. Else it is record. In the first computation
// of an upgraded KG (identity_upgrade) what would be record is upgrade: a release before this one kept the two apart, or together (ADR-0266 decision 6). A merge also
// keeps the identity keys of the absorbed object
// (diff_eventkeys.go).

const eventUpgradeSQL = "UPDATE {cevent} SET cause = 'upgrade' WHERE event_kind IN ('merge', 'split', 'scatter') AND cause = 'record'"

// eventMergeSQL: the one of several objects an object went into is one that took its own records, the first by id. $4 are the numbers of the objects the changed
// decisions reach and $5 their ids.
var eventMergeSQL = "INSERT INTO {cevent} (retired_obj_no, into_obj_no, event_kind, cause) SELECT DISTINCT ON (m.obj_no) m.obj_no, m.to_no, 'merge', " +
	"CASE WHEN m.via = 2 THEN 'parent_merge' WHEN m.obj_no = ANY($4::text::bigint[]) OR m.to_no = ANY($4::text::bigint[]) OR n.ref = ANY($5::text::text[]) OR (SELECT true FROM unnest($1::text::smallint[], $2::text::bytea[], $3::text::bytea[]) AS d(type_no, a, b) " +
	"WHERE ({XA} AND {YB}) OR ({XB} AND {YA}) LIMIT 1) " +
	"OR " + eventPlaced("o.ref", "COALESCE(t.ref, n.ref)") + " THEN 'decision' ELSE 'record' END " +
	"FROM {move} m JOIN {objrun} c ON c.obj_no = m.obj_no AND c.why = {RETIRE} JOIN {obj} o ON o.obj_no = m.obj_no AND o.retired_seq IS NULL " +
	"LEFT JOIN {obj} t ON t.obj_no = m.to_no LEFT JOIN {newobj} n ON n.obj_no = m.to_no " +
	"WHERE m.keyed AND (SELECT true FROM {stobj} so WHERE so.obj_no = m.obj_no LIMIT 1) IS NULL " +
	// an object that closes with no record of its own moving does not go into one that it had absorbed and that comes back: that one is split off it
	"AND (m.native OR (SELECT e.event_kind = 'merge' AND e.into_obj_no = m.obj_no FROM {idev} e WHERE e.retired_obj_no = m.to_no ORDER BY e.change_seq DESC, e.ord DESC LIMIT 1) IS NOT TRUE) " +
	"ORDER BY m.obj_no, m.native DESC, COALESCE(t.ref, n.ref) COLLATE \"C\""

// eventSplitSQL: an object that was not open and has a line of another, or records that a merge had brought to another, was split off it. $1 are the numbers of the
// objects the changed decisions reach and $2 their ids.
const eventSplitSQL = "INSERT INTO {cevent} (retired_obj_no, into_obj_no, event_kind, cause) SELECT DISTINCT ON (m.to_no) m.to_no, m.obj_no, 'split', " +
	"CASE WHEN bool_or(m.via = 2) OVER (PARTITION BY m.to_no) THEN 'parent_merge' " +
	"WHEN bool_or(m.obj_no = ANY($1::text::bigint[]) OR m.to_no = ANY($1::text::bigint[]) OR COALESCE(n.ref = ANY($2::text::text[]), false)) OVER (PARTITION BY m.to_no) " +
	"THEN 'decision' ELSE 'record' END " +
	"FROM {move} m JOIN {stobj} so ON so.obj_no = m.to_no LEFT JOIN {obj} t ON t.obj_no = m.to_no LEFT JOIN {newobj} n ON n.obj_no = m.to_no " +
	"LEFT JOIN {obj} f ON f.obj_no = m.obj_no " +
	"WHERE (m.keyed OR NOT m.native) AND (t.obj_no IS NULL OR t.retired_seq IS NOT NULL) " +
	"AND (SELECT true FROM {cevent} g WHERE g.retired_obj_no = m.obj_no AND g.into_obj_no = m.to_no LIMIT 1) IS NULL " +
	"ORDER BY m.to_no, m.native, f.ref COLLATE \"C\" ON CONFLICT DO NOTHING"

// eventLeftSQL are the objects that close and did not go into another by a line of the index, with the moves of their own records to objects that stay: what the
// records of such an object went to. $1 and $2 are those of eventSplitSQL.
const eventLeftFrom = "FROM {move} m JOIN {obj} o ON o.obj_no = m.obj_no AND o.retired_seq IS NULL LEFT JOIN {obj} t ON t.obj_no = m.to_no LEFT JOIN {newobj} n ON n.obj_no = m.to_no " +
	"WHERE m.native AND (SELECT true FROM {drow} r WHERE r.kind = {KO} AND r.type_no = o.type_no AND r.ref = o.ref AND r.change_kind = {CR} LIMIT 1) " +
	"AND (SELECT true FROM {cevent} g WHERE g.retired_obj_no = m.obj_no LIMIT 1) IS NULL " +
	"AND (SELECT true FROM {drow} r WHERE r.kind = {KO} AND r.type_no = o.type_no AND r.ref = COALESCE(t.ref, n.ref) AND r.change_kind = {CR} LIMIT 1) IS NULL "

// eventSeveral says that the records of the object of m went to more than one object.
const eventSeveral = "(SELECT true FROM {move} w WHERE w.obj_no = m.obj_no AND w.to_no <> m.to_no AND w.native LIMIT 1)"

// eventWentSQL: an object whose records all went to one other, with no line of the index going along (the key it was found by is another now), is told as that one:
// its old id is followed there (cause redirect, which is no decision to take back).
const eventWentSQL = "INSERT INTO {cevent} (retired_obj_no, into_obj_no, event_kind, cause) SELECT m.obj_no, m.to_no, 'merge', 'redirect' " + eventLeftFrom +
	"AND " + eventSeveral + " IS NULL ON CONFLICT DO NOTHING"

// eventScatteredSQL: an object whose records went to several others is split into them: each is told as split off it. It is a split that calc_event holds as
// scatter: the apply writes it with the row of the object that closes, since the other one may have no row (an object that was there and shows nothing new).
const eventScatteredSQL = "INSERT INTO {cevent} (retired_obj_no, into_obj_no, event_kind, cause) SELECT DISTINCT ON (m.to_no) m.to_no, m.obj_no, 'scatter', " +
	"CASE WHEN m.obj_no = ANY($1::text::bigint[]) OR m.to_no = ANY($1::text::bigint[]) OR COALESCE(n.ref = ANY($2::text::text[]), false) THEN 'decision' ELSE 'record' END " +
	eventLeftFrom + "AND " + eventSeveral + " ORDER BY m.to_no, o.ref COLLATE \"C\" ON CONFLICT DO NOTHING"

// eventPlaced says that a tree of the decisions of same of the run holds both objects the expressions name.
func eventPlaced(x, y string) string {
	k := strconv.Itoa(placeSame)
	return "(SELECT true FROM {place} p JOIN {place} q ON q.kind = " + k + " AND q.side = p.side WHERE p.kind = " + k + " AND p.ref = " + x + " AND q.ref = " + y + " LIMIT 1)"
}

const eventReviveSQL = "INSERT INTO {cevent} (retired_obj_no, into_obj_no, event_kind) SELECT o.obj_no, o.obj_no, 'revive' " +
	"FROM {stobj} so JOIN {obj} o ON o.obj_no = so.obj_no AND o.retired_seq IS NOT NULL ON CONFLICT DO NOTHING"

// eventBornSQL notes the objects of decisions of same that are one with another object and that the history does not say so of: an object a KG made again never had, as
// much as one that closed without a merge. The apply tells each as a merge (ADR-0266 decision 10: every decision of same that holds is in the history, so that it can
// be taken back). The survivor of a tree that this KG never had, while the group it is in has another id (the KG has not read its records first), is told as an old id
// of that object (cause redirect): decisions made elsewhere name it. The candidates of the first rank do not take an object that never lived for a survivor that is in
// the KG (decisionMarkSteps).
var eventBornSQL = "INSERT INTO {born} (ref, into_ref, type_no, cause, rep_hash, rep_feed) SELECT DISTINCT ON (p.ref) p.ref, g.ref, p.type_no, " +
	"CASE WHEN p.ref = p.other THEN 'redirect' ELSE 'decision' END, substring(sha256(convert_to(s.source_id || chr(31) || d.dataset_id || chr(31) || x.key, 'UTF8')) from 1 for 16), " +
	"k.feed_no FROM {place} p " +
	"JOIN {key} k ON k.type_no = p.type_no AND k.sig_hash = p.raw AND k.anc_sigs IS NOT DISTINCT FROM p.anc_sigs JOIN {gmem} g ON g.rid = k.rid AND g.feed_no = k.feed_no " +
	"JOIN {rec} x ON x.rid = k.rid JOIN {ds} d ON d.dataset_no = x.dataset_no JOIN {srcst} s ON s.src_no = x.src_no " +
	"WHERE p.kind = " + strconv.Itoa(placeSame) + " AND g.ref <> p.ref " +
	"AND (p.ref <> p.other OR (SELECT true FROM {obj} o WHERE o.ref = p.ref LIMIT 1) IS NULL) " +
	"AND (SELECT true FROM {obj} o WHERE o.ref = p.ref AND o.retired_seq IS NULL LIMIT 1) IS NULL AND (SELECT true FROM {newobj} n WHERE n.ref = p.ref LIMIT 1) IS NULL " +
	"AND (SELECT e.event_kind FROM {obj} o JOIN {idev} e ON e.retired_obj_no = o.obj_no WHERE o.ref = p.ref ORDER BY e.change_seq DESC, e.ord DESC LIMIT 1) IS DISTINCT FROM 'merge' " +
	"AND (SELECT true FROM {obj} o JOIN {cevent} c ON c.retired_obj_no = o.obj_no WHERE o.ref = p.ref LIMIT 1) IS NULL " +
	"ORDER BY p.ref, g.ref COLLATE \"C\", s.source_id, d.dataset_id, x.key"

// eventLinksSQL writes the map of the link ids of a merge or a split: a link of the object the records left (f) that the difference closes, and the link the run
// stages, or the KG has, with the same type and discriminator where f is the object they went to (t) and an end that merged is what it went into.
const eventLinksSQL = "WITH ev AS (SELECT retired_obj_no AS id, CASE WHEN event_kind = 'merge' THEN retired_obj_no ELSE into_obj_no END AS f, " +
	"CASE WHEN event_kind = 'merge' THEN into_obj_no ELSE retired_obj_no END AS t FROM {cevent} WHERE event_kind <> 'revive'), " +
	"old AS (SELECT ev.id, ev.f, ev.t, l.ref, l.type_no, l.discriminator, l.src, l.dst FROM ev CROSS JOIN LATERAL (" +
	"SELECT k.ref, k.type_no, k.discriminator, k.src, k.dst FROM {link} k WHERE k.src = ev.f UNION SELECT k.ref, k.type_no, k.discriminator, k.src, k.dst FROM {link} k WHERE k.dst = ev.f) l " +
	"WHERE (SELECT true FROM {drow} r WHERE r.kind = {KL} AND r.type_no = l.type_no AND r.ref = l.ref AND r.change_kind = {CR} LIMIT 1)), " +
	"moved AS (SELECT o.id, o.ref, o.type_no, o.discriminator, CASE WHEN o.src = o.f THEN o.t ELSE COALESCE(a.into_obj_no, o.src) END AS src, " +
	"CASE WHEN o.dst = o.f THEN o.t ELSE COALESCE(b.into_obj_no, o.dst) END AS dst FROM old o " +
	"LEFT JOIN {cevent} a ON a.retired_obj_no = o.src AND a.event_kind = 'merge' LEFT JOIN {cevent} b ON b.retired_obj_no = o.dst AND b.event_kind = 'merge'), " +
	"made AS (SELECT m.id, m.ref AS old, s.ref AS new FROM moved m JOIN {stlink} s ON s.src = m.src AND s.dst = m.dst AND s.type_no = m.type_no AND s.discriminator = m.discriminator " +
	"UNION SELECT m.id, m.ref, k.ref FROM moved m JOIN {link} k ON k.src = m.src AND k.dst = m.dst AND k.type_no = m.type_no AND k.discriminator = m.discriminator) " +
	"UPDATE {cevent} e SET link_map = z.map FROM (SELECT id, jsonb_agg(jsonb_build_array(old, new) ORDER BY old COLLATE \"C\", new COLLATE \"C\") AS map FROM made " +
	"WHERE old <> new GROUP BY id) z WHERE e.retired_obj_no = z.id"

// eventHasKey says that the object the expression names has, or is given, the key of a side of a decision (the row d).
func eventHasKey(obj, side string) string {
	cond := "x.type_no = d.type_no AND x.ctx_no = 0 AND x.sig_hash = d." + side + " AND x.obj_no = " + obj
	return "(" + isoHas("{okey}", cond) + " OR " + isoHas("{newkey}", cond) + ")"
}

// samePairs are the pairs of keys that a decision of the run says are one thing, as the arrays eventMergeSQL reads.
func samePairs(exceptions []identException) []any {
	var types, as, bs []string
	for _, x := range exceptions {
		if _, err := hex.DecodeString(x.A + x.B); err != nil || !x.Same {
			continue
		}
		types, as, bs = append(types, strconv.Itoa(x.Type)), append(as, `"\\x`+x.A+`"`), append(bs, `"\\x`+x.B+`"`)
	}
	array := func(items []string) string { return "{" + strings.Join(items, ",") + "}" }
	return []any{array(types), array(as), array(bs)}
}

// events writes the identity events of the run, after the rows of the difference: the closed links and the objects that open are known.
func (r *diffRun) events(ctx context.Context, tx *sql.Tx) error {
	if err := r.mergesAndSplits(ctx, tx); err != nil {
		return err
	}
	for _, s := range []struct{ what, query string }{
		{"tell the objects that come back", eventReviveSQL},
		{"map the links of the objects that merge or split", eventLinksSQL},
		{"keep the representative records of the merges", strings.NewReplacer("{rkey}", r.sp.Ref(pgschema.TableRecordKey),
			"{CLOSED}", strconv.Itoa(int(pgschema.CalcWhyClosed))).Replace(eventRepSQL())},
	} {
		if _, err := r.exec(ctx, tx, s.what, s.query); err != nil {
			return err
		}
	}
	if r.upgrade {
		query := strings.NewReplacer("{rref}", r.sp.Ref(pgschema.TableRecordRef), "{rkey}", r.sp.Ref(pgschema.TableRecordKey),
			"{CLOSED}", strconv.Itoa(int(pgschema.CalcWhyClosed))).Replace(eventUpgradeRepSQL())
		if _, err := r.exec(ctx, tx, "keep the representative records of the merges of the upgrade", query); err != nil {
			return err
		}
	}
	return r.redirects(ctx, tx)
}

// mergesAndSplits tells the merges, with the keys of the absorbed objects, and the splits, each with its cause.
func (r *diffRun) mergesAndSplits(ctx context.Context, tx *sql.Tx) error {
	reached, err := r.reached(ctx, tx)
	if err != nil {
		return err
	}
	changed := textArray(r.changed)
	merge := strings.NewReplacer("{XA}", eventHasKey("m.obj_no", "a"), "{XB}", eventHasKey("m.obj_no", "b"),
		"{YA}", eventHasKey("m.to_no", "a"), "{YB}", eventHasKey("m.to_no", "b")).Replace(eventMergeSQL)
	if _, err := r.exec(ctx, tx, "tell the objects that merge", merge, append(samePairs(r.exceptions), reached, changed)...); err != nil {
		return err
	}
	if _, err := r.exec(ctx, tx, "tell the objects whose records went to one other", eventWentSQL); err != nil {
		return err
	}
	if err := r.eventKeys(ctx, tx); err != nil {
		return err
	}
	if r.decided {
		if _, err := r.exec(ctx, tx, "tell the objects of decisions that never were", eventBornSQL); err != nil {
			return err
		}
	}
	if _, err := r.exec(ctx, tx, "tell the objects that are split off", eventSplitSQL, reached, changed); err != nil {
		return err
	}
	if _, err := r.exec(ctx, tx, "tell the objects whose records went apart", eventScatteredSQL, reached, changed); err != nil {
		return err
	}
	if !r.upgrade {
		return nil
	}
	_, err = r.exec(ctx, tx, "tell the merges and splits of the upgrade", eventUpgradeSQL)
	return err
}

// reached are the numbers of the objects the changed decisions reach: the objects of their ids and what each went into by the history, as the array the statements of
// the merges and the splits read.
func (r *diffRun) reached(ctx context.Context, tx *sql.Tx) (string, error) {
	var nos []string
	if len(r.changed) > 0 {
		err := r.query(ctx, tx, "read the objects the changed decisions reach", followSQL, func(rows *sql.Rows) error {
			var no int64
			err := rows.Scan(&no)
			nos = append(nos, strconv.FormatInt(no, 10))
			return err
		}, textArray(r.changed))
		if err != nil {
			return "", err
		}
	}
	return "{" + strings.Join(nos, ",") + "}", nil
}
