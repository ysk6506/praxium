package pgingest

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What a person is told of a decision besides its state (ADR-0266 decisions 4, 6 and 8): an object this KG has nothing of, representative records that give none of the
// keys of their object, the values that differed when two became one, and a decision that is not kept because an object is left as it is.

// The kinds of the problems of a computed decision, as duplicates.ApplyProblem spells them.
const (
	problemValueDiffers = "merge_value_differs"
	problemContradicted = "decision_contradicted"
	problemMergeRefused = "merge_refused"
)

// identProblem is one problem of a computed decision, written as duplicates.ApplyProblem is read.
type identProblem struct {
	Kind     string `json:"kind"`
	Location string `json:"location"`
	Grade    string `json:"grade,omitempty"`
	// Held marks the two values an object holds of a strong key (identify_held.go), which every run tells anew.
	Held bool `json:"held,omitempty"`
}

// The places (ApplyProblem.Location) of the problems a computed decision has.
const (
	whyFrozen       = "object_frozen"
	whyNoPlace      = "no_place"
	whyCheck        = "check_records"
	whyRecords      = "records"
	whyParentMerged = "parent_merged"
)

// toBeSeen are the pairs of the rows with an object that has no place in this KG, and the pairs with an object whose representative records are here and give none of
// its keys. records are the hits of the representative records by their hash.
func toBeSeen(rows []identRow, found, records map[string][]placeHit) (noPlace, check [][2]string) {
	for _, row := range rows {
		pair := pairOfRow(row)
		if len(found[row.Sides[0].Object]) == 0 || len(found[row.Sides[1].Object]) == 0 {
			noPlace = append(noPlace, pair)
		}
		if givesNone(row.Sides[0], found, records) || givesNone(row.Sides[1], found, records) {
			check = append(check, pair)
		}
	}
	return noPlace, check
}

// givesNone says that representative records of the side are in this KG and none of them gives a key of the object: one the row keeps, or the one that makes its id.
func givesNone(side identSide, found, records map[string][]placeHit) bool {
	keys := map[string]bool{}
	for _, k := range side.Keys {
		keys[k] = true
	}
	var given []placeHit
	for _, p := range side.Records {
		given = append(given, records[p.Hash]...)
	}
	if len(given) == 0 || len(keys) == 0 {
		return false
	}
	return !slices.ContainsFunc(given, func(h placeHit) bool { return keys[h.key.raw] })
}

// identDiffer is a value the two objects of a decision of same have differently: its name and the grade of the one of the object that goes.
type identDiffer struct {
	Pair     [2]string `json:"pair"`
	Property string    `json:"property"`
	Grade    string    `json:"grade"`
	Held     bool      `json:"held,omitempty"`
}

// differsSQL are the values the two objects of the pairs ($1 stays, $2 goes) have differently, while both are there. {type} is the table of their type.
const differsSQL = "SELECT u.a, u.b, k.no, COALESCE((g.doc->k.no)->>'g', '') FROM unnest($1::text::text[], $2::text::text[]) u(a, b) JOIN {obj} x ON x.ref = u.a AND x.retired_seq IS NULL " +
	"JOIN {obj} y ON y.ref = u.b AND y.retired_seq IS NULL JOIN {type} s ON s.obj_no = x.obj_no JOIN {type} g ON g.obj_no = y.obj_no CROSS JOIN LATERAL jsonb_object_keys(s.doc) k(no) " +
	"WHERE g.doc ? k.no AND (s.doc->k.no)->'v' IS DISTINCT FROM (g.doc->k.no)->'v' ORDER BY 1, 2, 3"

// sameByType are the objects of the rows of same, by their type: the ones that stay and the ones that go.
func sameByType(rows []identRow) (types []int, stay, gone map[int][]string) {
	stay, gone = map[int][]string{}, map[int][]string{}
	for _, row := range rows {
		if !row.Same {
			continue
		}
		a, b := row.Sides[0].Object, row.Sides[1].Object
		if row.Survivor == b {
			a, b = b, a
		}
		if _, ok := stay[row.Type]; !ok {
			types = append(types, row.Type)
		}
		stay[row.Type], gone[row.Type] = append(stay[row.Type], a), append(gone[row.Type], b)
	}
	slices.Sort(types)
	return types, stay, gone
}

// strongProperties are the properties of the strong keys of the feeds, each as "type.name".
func (st *identState) strongProperties() map[string]bool {
	out := map[string]bool{}
	for _, f := range st.Feeds {
		for _, k := range f.Keys {
			if !k.Strong {
				continue
			}
			for _, name := range strings.Split(st.PropertyNames[strconv.Itoa(f.TypeNo)+".k"+strconv.Itoa(k.ModelOrd)], "+") {
				out[strconv.Itoa(f.TypeNo)+"."+name] = true
			}
		}
	}
	return out
}

// differs keeps the values that differ between the objects the decisions of same are about to make one, before anything of them is written. The properties of the strong
// keys are not compared here: the two values of a strong key are told in one place, of the object that holds them (identify_held.go), once and for as long as it does.
func (r *identRun) differs(ctx context.Context, tx *sql.Tx) error {
	r.st.Differs = nil
	types, stay, gone := sameByType(r.st.Decisions)
	for _, typ := range types {
		query := r.q(strings.ReplaceAll(differsSQL, "{type}", r.t(pgschema.TypeTable(typ))))
		if err := r.readDiffers(ctx, tx, typ, query, stay[typ], gone[typ]); err != nil {
			return err
		}
	}
	return nil
}

func (r *identRun) readDiffers(ctx context.Context, tx *sql.Tx, typ int, query string, stay, gone []string) error {
	strong := r.st.strongProperties()
	rows, err := tx.QueryContext(ctx, query, textArray(stay), textArray(gone))
	if err != nil {
		return dbErr(err, "compare the values of the objects of the decisions")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var a, b, attr, grade string
		if err := rows.Scan(&a, &b, &attr, &grade); err != nil {
			return dbErr(err, "read a value that differs")
		}
		if name := r.st.PropertyNames[strconv.Itoa(typ)+"."+attr]; name != "" && !strong[strconv.Itoa(typ)+"."+name] {
			r.st.Differs = append(r.st.Differs, identDiffer{Pair: [2]string{min(a, b), max(a, b)}, Property: name, Grade: grade})
		}
	}
	return dbErr(rows.Err(), "compare the values of the objects of the decisions")
}

// The decisions that are not kept although nothing contradicts them, once what the run computed is applied (ADR-0266 decision 8): a pair of same that are still two
// objects, and a pair of different of which one stands merged into the other with no record of its own to be split by. Only an object that is left as it is does that.
const (
	stillTwoSQL = "SELECT u.a, u.b FROM unnest($1::text::text[], $2::text::text[]) u(a, b) JOIN {obj} x ON x.ref = u.a AND x.retired_seq IS NULL " +
		"JOIN {obj} y ON y.ref = u.b AND y.retired_seq IS NULL WHERE u.a <> u.b"
	stillOneSQL = "SELECT u.a, u.b FROM unnest($1::text::text[], $2::text::text[]) u(a, b) JOIN {obj} x ON x.ref = u.a JOIN {obj} y ON y.ref = u.b " +
		"CROSS JOIN LATERAL (VALUES (x.obj_no, y.obj_no), (y.obj_no, x.obj_no)) v(gone, into_no) JOIN {obj} k ON k.obj_no = v.into_no AND k.retired_seq IS NULL " +
		"CROSS JOIN LATERAL (SELECT e.event_kind, e.into_obj_no, e.cause FROM {idev} e WHERE e.retired_obj_no = v.gone ORDER BY e.change_seq DESC, e.ord DESC LIMIT 1) l " +
		"WHERE l.event_kind = 'merge' AND l.cause IS DISTINCT FROM 'parent_merge' AND l.into_obj_no = v.into_no " +
		"AND (SELECT true FROM {rref} f WHERE f.target_no = v.into_no AND f.role = {IDENT} LIMIT 1) IS NULL"
)

// notKept are the pairs of the decisions the computation left as they were.
func notKept(ctx context.Context, tx *sql.Tx, st identState, q func(string) string) (map[[2]string]bool, error) {
	out := map[[2]string]bool{}
	for _, same := range []bool{true, false} {
		var as, bs []string
		for _, row := range st.Decisions {
			if row.Same == same {
				pair := pairOfRow(row)
				as, bs = append(as, pair[0]), append(bs, pair[1])
			}
		}
		if len(as) == 0 {
			continue
		}
		query := stillOneSQL
		if same {
			query = stillTwoSQL
		}
		if err := readPairs(ctx, tx, q(query), out, textArray(as), textArray(bs)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func readPairs(ctx context.Context, tx *sql.Tx, query string, into map[[2]string]bool, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return dbErr(err, "find the decisions that are not kept")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pair [2]string
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			return dbErr(err, "read a decision that is not kept")
		}
		into[pair] = true
	}
	return dbErr(rows.Err(), "find the decisions that are not kept")
}

// resultOf is the state of the decision of a pair and what a person is told of it.
func (st identState) resultOf(pair [2]string, against, frozen map[[2]string]bool) (string, []identProblem) {
	state, out := resultApplied, []identProblem{}
	refused := func(why string) {
		out = append(out, identProblem{Kind: problemMergeRefused, Location: why})
	}
	switch {
	case against[pair]:
		why := whyRecords
		if !slices.Contains(st.Against, pair) && !slices.Contains(st.Against, [2]string{pair[1], pair[0]}) {
			why = whyParentMerged
		}
		state, out = resultContradicted, append(out, identProblem{Kind: problemContradicted, Location: why})
	case frozen[pair]:
		state = resultBlocked
		refused(whyFrozen)
	}
	if slices.Contains(st.NoPlace, pair) {
		refused(whyNoPlace)
	}
	if slices.Contains(st.Check, pair) {
		refused(whyCheck)
	}
	if state != resultApplied {
		return state, out
	}
	for _, d := range st.Differs {
		if d.Pair == pair {
			out = append(out, identProblem{Kind: problemValueDiffers, Location: d.Property, Grade: d.Grade, Held: d.Held})
		}
	}
	return state, out
}

// ownFeedGiven refuses an identification that is given no feed of the run's own source. The turn of the decisions has none: it reads no source (ADR-0266
// decision 7).
func ownFeedGiven(ctx context.Context, tx *sql.Tx, runNo, srcNo int64, feeds []ingest.IdentifyFeed) error {
	if slices.ContainsFunc(feeds, func(f ingest.IdentifyFeed) bool { return f.SrcNo == srcNo }) {
		return nil
	}
	var id string
	err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColSourceID+" FROM "+pgschema.TableSourceState+" WHERE "+pgschema.ColSrcNo+" = $1", srcNo).Scan(&id)
	switch {
	case err != nil && !isNoRows(err):
		return dbErr(err, "read the source of the run")
	case id == ingest.DecisionSourceID:
		return nil
	}
	return kernel.Errorf(kernel.CodeInvalidValue, "the identification of the run %d is given no feed of its own source %d", runNo, srcNo)
}
