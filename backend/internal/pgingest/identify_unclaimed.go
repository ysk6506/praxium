package pgingest

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// A claim of an identifier follows the rule of the line of the index (ADR-0266 decision 2.4): a value that is nobody's is the identifier of no object, and a pair that a
// decision of different took a key from gets no identifier of that key. The units that take the keys away note the claims that go with them, and the unit that decides
// the identifiers gives the noted ones to no object: they are lost claims, so that their records are read again and told as those of a claim that names another object.

// identUnclaimed is the part of the place of the identification that says that some claims are noted.
type identUnclaimed struct {
	Unclaimed bool `json:"unclaimed,omitempty"`
}

// claimsOfPairsSQL are the claims of the pairs $1, found by the record.
const claimsOfPairsSQL = "SELECT t.pid, c.scheme_no, c.value_hash, c.value FROM unnest($1::text::bigint[]) AS t(pid) CROSS JOIN LATERAL (SELECT x.scheme_no, x.value_hash, x.value " +
	"FROM {claim} x WHERE x.rid = t.pid / 1024 AND x.feed_no = t.pid % 1024 AND NOT x.held OFFSET 0) c"

const noteUnclaimedSQL = "INSERT INTO {xkey} (kind, key_no, key_hash) SELECT u.kind, u.key_no, decode(u.h, 'hex') FROM unnest($1::text::smallint[], $2::text::bigint[], $3::text::text[]) " +
	"AS u(kind, key_no, h) ON CONFLICT DO NOTHING"

// takenKey is a key a pair lost: its name (type, context and signature) and whether the key is nobody's (else only this pair lost it).
type takenKey struct {
	key      string
	disputed bool
}

// noteUnclaimed notes the claims that are made of the keys the pairs lose.
func (r *identRun) noteUnclaimed(ctx context.Context, tx *sql.Tx, s splits) error {
	taken, pids := map[int64][]takenKey{}, []string{}
	add := func(pairs, keys []string, disputed bool) {
		for i, p := range pairs {
			pid, _ := strconv.ParseInt(p, 10, 64)
			if taken[pid] == nil {
				pids = append(pids, p)
			}
			taken[pid] = append(taken[pid], takenKey{keys[i], disputed})
		}
	}
	add(s.pids, s.keys, true)
	add(s.parted, s.partedKeys, false)
	if len(pids) == 0 {
		return nil
	}
	kinds, nos, hashes, err := r.unclaimedOf(ctx, tx, taken, pids)
	if err != nil || len(kinds) == 0 {
		return err
	}
	r.st.Unclaimed = true
	_, err = r.exec(ctx, tx, "note the claims of the keys that are taken", r.q(noteUnclaimedSQL), textArray(kinds), textArray(nos), textArray(hashes))
	return err
}

// unclaimedOf are the notes of the claims of the pairs that are made of a key the pair loses: the kind (a value that is nobody's, or a value this pair does not
// claim), the pair for the second kind, and the type, the scheme and the hash of the value.
func (r *identRun) unclaimedOf(ctx context.Context, tx *sql.Tx, taken map[int64][]takenKey, pids []string) (kinds, nos, hashes []string, err error) {
	schemes := map[int]string{}
	for name, no := range r.st.Schemes {
		schemes[no] = name
	}
	rows, err := tx.QueryContext(ctx, r.q(claimsOfPairsSQL), textArray(pids))
	if err != nil {
		return nil, nil, nil, dbErr(err, "read the claims of the pairs that lose a key")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pid int64
		var scheme int
		var valueHash []byte
		var value string
		if err := rows.Scan(&pid, &scheme, &valueHash, &value); err != nil {
			return nil, nil, nil, dbErr(err, "read a claim of a pair that loses a key")
		}
		sig, ok := ingest.ExceptionKeyHash(schemes[scheme], value)
		if !ok {
			continue
		}
		for _, k := range taken[pid] {
			if !strings.HasSuffix(k.key, ":"+hex.EncodeToString(sig[:])) {
				continue
			}
			typ, _ := strconv.Atoi(k.key[:strings.IndexByte(k.key, ':')])
			mark := binary.BigEndian.AppendUint16(nil, uint16(typ))
			mark = append(binary.BigEndian.AppendUint32(mark, uint32(scheme)), valueHash...)
			kind, no := xkClaimNobodys, int64(0)
			if !k.disputed {
				kind, no = xkClaimParted, pid
			}
			kinds, nos, hashes = append(kinds, expNum(kind)), append(nos, strconv.FormatInt(no, 10)), append(hashes, hex.EncodeToString(mark))
		}
	}
	return kinds, nos, hashes, dbErr(rows.Err(), "read the claims of the pairs that lose a key")
}

// unclaimedSQL are the joins that tell the noted claims among the claims c, and the condition that says a claim is noted; false when none is noted.
func (r *identRun) unclaimedSQL() (joins, noted string) {
	if !r.st.Unclaimed {
		return "", "false"
	}
	note := func(alias string, kind int16, pair string) string {
		return " LEFT JOIN LATERAL (SELECT 1 AS hit FROM {xkey} m WHERE m.kind = " + expNum(kind) + " AND m.key_no = " + pair + " AND m.key_hash = ct.h LIMIT 1) " + alias + " ON true"
	}
	return " CROSS JOIN LATERAL (SELECT int2send(y.type_no) || int4send(c.scheme_no::int) || c.value_hash AS h FROM {key} y WHERE y.rid = c.rid AND y.feed_no = c.feed_no LIMIT 1) ct" +
		note("cn", xkClaimNobodys, "0") + note("cp", xkClaimParted, "c.rid * 1024 + c.feed_no"), "(cn.hit IS NOT NULL OR cp.hit IS NOT NULL)"
}
