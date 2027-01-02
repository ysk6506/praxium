package pgingest

import (
	"context"
	"database/sql"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The decisions of people in the identification (ADR-0266 decisions 2 and 4, REQ-1706). The objects of a decision are found by what stands for them now (identify_places.go);
// the keys of a tree of same are joined before the keys of the records, by a slot more of the key that leads the tree in each pair that holds a key of it, and a group
// that holds keys of both sides of a different is split (identify_connect.go).

// identException is a decision as the place of the identification keeps it: the keys are the hex of their signatures.
type identException struct {
	Type int    `json:"type"`
	A    string `json:"a"`
	B    string `json:"b"`
	Same bool   `json:"same,omitempty"`
}

// identRow is one row of the decisions: its two objects with what finds where each stands, and the one that stays when the two are one.
type identRow struct {
	Type     int          `json:"type"`
	Same     bool         `json:"same,omitempty"`
	Survivor string       `json:"survivor,omitempty"`
	Sides    [2]identSide `json:"sides"`
	// TypeID and Hash are what the result of the row is told under (identify_results.go); a row without a hash has none.
	TypeID string `json:"type_id,omitempty"`
	Hash   string `json:"hash,omitempty"`
}

type identSide struct {
	Object  string     `json:"object"`
	Keys    []string   `json:"keys,omitempty"`
	Records []identRep `json:"records,omitempty"`
}

// identRep is a representative record: the feed and the hex of the hash of source, dataset and original key.
type identRep struct {
	Feed string `json:"feed"`
	Hash string `json:"hash"`
}

// identExceptionsOf puts the decisions of the start into the place of the run.
func identExceptionsOf(rows []ingest.IdentityException) []identException {
	out := make([]identException, 0, len(rows))
	for _, x := range rows {
		if x.A == (ingest.KeyHash{}) {
			continue
		}
		out = append(out, identException{Type: x.TypeNo, A: hex.EncodeToString(x.A[:]), B: hex.EncodeToString(x.B[:]), Same: x.Same})
	}
	return out
}

// identRowsOf are the rows of the decisions of the start, each once. An edge that carries no sides is a row of its two keys: each side is named by its key, and the side the
// edge prefers stays.
func identRowsOf(edges []ingest.IdentityException) []identRow {
	var out []identRow
	seen := map[string]bool{}
	for _, x := range edges {
		row := identRow{Type: x.TypeNo, Same: x.Same, Survivor: x.Survivor, TypeID: x.TypeID, Hash: x.RowHash}
		if len(x.Sides) == 2 {
			for i, s := range x.Sides {
				row.Sides[i] = identSideOf(s)
			}
		} else {
			a, b := hex.EncodeToString(x.A[:]), hex.EncodeToString(x.B[:])
			row.Sides = [2]identSide{{Object: "a:" + a, Keys: []string{a}}, {Object: "b:" + b, Keys: []string{b}}}
			if x.Same {
				row.Survivor = row.Sides[0].Object
				for _, k := range x.Prefer {
					row.Sides[0].Keys = append(row.Sides[0].Keys, hex.EncodeToString(k[:]))
				}
				slices.Sort(row.Sides[0].Keys)
				row.Sides[0].Keys = slices.Compact(row.Sides[0].Keys)
			}
		}
		id := strconv.Itoa(row.Type) + " " + strconv.FormatBool(row.Same) + " " + row.Sides[0].Object + " " + row.Sides[1].Object
		if !seen[id] {
			seen[id] = true
			out = append(out, row)
		}
	}
	return out
}

func identSideOf(s ingest.ExceptionSide) identSide {
	out := identSide{Object: s.Object}
	for _, k := range s.Keys {
		out.Keys = append(out.Keys, hex.EncodeToString(k[:]))
	}
	for _, p := range s.Records {
		out.Records = append(out.Records, identRep{Feed: p.Feed, Hash: hex.EncodeToString(p.Hash[:])})
	}
	slices.Sort(out.Keys)
	return out
}

// excArrays are the decisions of one verdict as the text of the arrays a statement unnests (cast there): the type, and the two keys. The keys are hex, so the text of
// a bytea array needs no escaping but the backslash of the hex form.
func (r *identRun) excArrays(same bool) (types, as, bs string, n int) {
	var ts, xa, xb []string
	for _, x := range r.st.Exceptions {
		if x.Same != same {
			continue
		}
		if _, err := hex.DecodeString(x.A); err != nil || x.A == "" {
			continue
		}
		if _, err := hex.DecodeString(x.B); err != nil || x.B == "" {
			continue
		}
		ts, xa, xb = append(ts, strconv.Itoa(x.Type)), append(xa, `"\\x`+x.A+`"`), append(xb, `"\\x`+x.B+`"`)
	}
	return "{" + strings.Join(ts, ",") + "}", "{" + strings.Join(xa, ",") + "}", "{" + strings.Join(xb, ",") + "}", len(ts)
}

// The kinds of calc_place: an object of a tree of same, and an object a decision of different keeps the groups of the keys from.
const (
	placeSame = 1
	placeBan  = 2
)

// anchorSQL gives every pair of the round that holds a key of a tree of same the key that leads the tree (the smallest of its keys the slots have), so that the pairs of
// the tree are one group. The slot added has the key ordinal below zero, which says that a decision gave the key, not the record. The slots of the objects of the tree are
// found from their places by the keys the run copied, once a round.
var anchorSQL = "WITH m AS MATERIALIZED (SELECT DISTINCT p.side AS tree, s.pid, s.rid, s.src_no, s.feed_no, s.key_ord, s.type_no, s.ctx_no, s.sig_hash, s.found_no FROM {place} p " +
	"JOIN {key} k ON k.type_no = p.type_no AND k.sig_hash = p.raw AND k.anc_sigs IS NOT DISTINCT FROM p.anc_sigs " +
	"JOIN {slot} s ON s.round_no = {R} AND s.rid = k.rid AND s.feed_no = k.feed_no AND s.key_ord = k.key_ord WHERE p.kind = " + strconv.Itoa(placeSame) + "), " +
	"a AS (SELECT DISTINCT ON (tree) tree, type_no, ctx_no, sig_hash, found_no FROM m ORDER BY tree, type_no, ctx_no, sig_hash), " +
	"n AS (SELECT DISTINCT ON (m.pid, m.tree) m.rid, m.src_no, m.feed_no, m.pid, m.key_ord, a.type_no, a.ctx_no, a.sig_hash, a.found_no FROM m JOIN a ON a.tree = m.tree " +
	"WHERE (SELECT true FROM {slot} y WHERE y.round_no = {R} AND y.pid = m.pid AND y.type_no = a.type_no AND y.ctx_no = a.ctx_no AND y.sig_hash = a.sig_hash LIMIT 1) IS NULL " +
	"ORDER BY m.pid, m.tree, m.key_ord) " +
	"INSERT INTO {slot} (rid, src_no, feed_no, pid, key_ord, type_no, ctx_no, sig_hash, round_no, found_no) " +
	"SELECT rid, src_no, feed_no, pid, -1 - key_ord, type_no, ctx_no, sig_hash, {R}, found_no FROM n"

// anchors adds the slots the trees of same make, when the slots of the round are all made.
func (r *identRun) anchors(ctx context.Context, tx *sql.Tx) error {
	if r.st.Places == 0 {
		return nil
	}
	if err := r.analyze(ctx, tx, pgschema.TableCalcSlot); err != nil {
		return err
	}
	_, err := r.exec(ctx, tx, "join the keys of the decisions of same", r.q(anchorSQL))
	return err
}
