package pgduplicates

import (
	"context"
	"database/sql"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

var _ duplicates.DisputeSource = (*Index)(nil)

// disputedSQL are the keys that are nobody's now with the live objects that claim each: a record that claims one is told of it (pgschema.ReasonDisputedKey), and what
// it claims is the key of its copy of the keys (record_key) that has no line in the index. It starts from the problems of the records, so a KG with none of these reads
// no key. {s} is the storage schema of the KG.
const disputedSQL = "SELECT DISTINCT k.type_no, k.ctx_no, k.sig_hash, o.ref, k.src_no, k.feed_no, k.key_ord FROM {s}.record_problem p " +
	"CROSS JOIN LATERAL (SELECT x.* FROM {s}.record_key x WHERE x.src_no = p.src_no AND x.dataset_no = p.dataset_no AND x.key = p.key AND x.feed_no = p.def_no " +
	"AND x.ctx_no IS NOT NULL AND (SELECT true FROM {s}.object_key i WHERE i.type_no = x.type_no AND i.ctx_no = x.ctx_no AND i.sig_hash = x.sig_hash LIMIT 1) IS NULL " +
	"OFFSET 0) k " +
	"CROSS JOIN LATERAL (SELECT y.target_no FROM {s}.record_ref y WHERE y.src_no = k.src_no AND y.dataset_no = k.dataset_no AND y.key = k.key AND y.role = $3 " +
	"AND y.def_no = k.feed_no OFFSET 0) f " +
	"JOIN {s}.object o ON o.obj_no = f.target_no AND o.retired_seq IS NULL " +
	"WHERE p.kind = $1 AND p.reason = $2 ORDER BY k.type_no, k.ctx_no, k.sig_hash, o.ref, k.src_no, k.feed_no, k.key_ord"

// claim is one object that claims a disputed key, with the feed and the place of the key, by which the key is named.
type claim struct {
	typeNo, feed, ord int
	src               int64
	value, ref        string
}

// Disputes implements duplicates.DisputeSource: the keys two objects or more claim and none of them has.
func (ix *Index) Disputes(ctx context.Context) ([]duplicates.Dispute, error) {
	schema, err := ix.schemaName(ctx)
	if err != nil {
		return nil, err
	}
	var out []duplicates.Dispute
	err = ix.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		claims, e := readClaims(ctx, tx, schema)
		if e != nil {
			return e
		}
		out, e = ix.disputesOf(ctx, tx, claims)
		return e
	})
	return out, pgconn.DBErr(err, "read the disputed keys of the KG")
}

func readClaims(ctx context.Context, tx *sql.Tx, schema string) ([]claim, error) {
	rows, err := tx.QueryContext(ctx, strings.ReplaceAll(disputedSQL, "{s}", pgschema.QuoteIdent(schema)),
		pgschema.ProblemIdentityConflict, pgschema.ReasonDisputedKey, pgschema.RefRoleIdentity)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []claim
	for rows.Next() {
		var c claim
		var ctxNo int64
		var sig []byte
		if err := rows.Scan(&c.typeNo, &ctxNo, &sig, &c.ref, &c.src, &c.feed, &c.ord); err != nil {
			return nil, err
		}
		c.value = strconv.Itoa(c.typeNo) + ":" + strconv.FormatInt(ctxNo, 10) + ":" + hex.EncodeToString(sig)
		out = append(out, c)
	}
	return out, rows.Err()
}

// disputesOf gathers the claims, which come in the order of their keys, into one dispute for each key that two objects or more claim.
func (ix *Index) disputesOf(ctx context.Context, tx *sql.Tx, claims []claim) ([]duplicates.Dispute, error) {
	names := keyNames{ix: ix, known: map[[3]int64]string{}}
	var out []duplicates.Dispute
	for from, to := 0, 0; from < len(claims); from = to {
		var objects []graph.ObjectID
		for last := ""; to < len(claims) && claims[to].value == claims[from].value; to++ {
			if claims[to].ref == last {
				continue
			}
			last = claims[to].ref
			id, err := kernel.ParseID[graph.ObjectKind](last)
			if err != nil {
				return nil, err
			}
			objects = append(objects, id)
		}
		if len(objects) < 2 {
			continue
		}
		t, name, err := names.of(ctx, tx, claims[from])
		if err != nil {
			return nil, err
		}
		out = append(out, duplicates.Dispute{Type: t, Key: name, Value: claims[from].value, Objects: objects})
	}
	return out, nil
}

// keyNameSQL is the place in the model of the key a feed has at a place, as the last run of the source that went through had the feed.
const keyNameSQL = "SELECT (k ->> 'ModelOrd')::int FROM (SELECT x.counts #> '{identify,feeds}' AS feeds FROM sync_run x WHERE x.src_no = $1 AND x.stage = 'succeeded' " +
	"AND x.counts ? 'identify' ORDER BY x.run_no DESC LIMIT 1) r CROSS JOIN LATERAL jsonb_array_elements(r.feeds) f CROSS JOIN LATERAL jsonb_array_elements(f -> 'Keys') k " +
	"WHERE (f ->> 'SrcNo')::bigint = $1 AND (f ->> 'Feed')::int = $2 AND (k ->> 'Ord')::int = $3"

// keyNames names the keys of the claims as the model names them: the scheme of the key, or its properties.
type keyNames struct {
	ix    *Index
	known map[[3]int64]string
}

// of gives the type of the objects of a claim and the name of its key. A key no run says the place of is named by nothing but its being disputed.
func (n keyNames) of(ctx context.Context, tx *sql.Tx, c claim) (model.ObjectTypeID, string, error) {
	reg := n.ix.reg()
	ot, ok := reg.ObjectTypeByNo(c.typeNo)
	if !ok {
		return model.ObjectTypeID{}, "", kernel.Errorf(kernel.CodeInternal, "the model has no type of the number %d", c.typeNo)
	}
	at := [3]int64{c.src, int64(c.feed), int64(c.ord)}
	if name, ok := n.known[at]; ok {
		return ot.ID, name, nil
	}
	var ord int
	err := tx.QueryRowContext(ctx, keyNameSQL, c.src, c.feed, c.ord).Scan(&ord)
	name := duplicates.DisputedKey
	switch keys := reg.IdentityKeys(ot.ID); {
	case err == sql.ErrNoRows:
	case err != nil:
		return ot.ID, "", err
	case ord >= 0 && ord < len(keys):
		name = nameOfKey(keys[ord])
	}
	n.known[at] = name
	return ot.ID, name, nil
}

// nameOfKey is the name the judge of the model has for a key (model.IdentityJudge).
func nameOfKey(k model.IdentityKey) string {
	if s := k.Scheme.String(); s != "" {
		return s
	}
	var parts []string
	for _, c := range k.Components {
		if p := c.Property.String(); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "+")
}
