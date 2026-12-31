package pgingest

import (
	"context"
	"database/sql"
	"encoding/hex"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The representative records of the objects of a decision (ADR-0266 decision 4): the records that gave the key the id of each object was made of, else the records that
// stand under it. The record is named by a hash of its source, dataset and original key, which is the same in every KG.

// givenSQL reads the records whose key made the id of an object of $1, at most $2 for each.
const givenSQL = "SELECT o.ref, x.src_no, x.feed_no, x.hash FROM unnest($1::text[]) AS o(ref) CROSS JOIN LATERAL (SELECT y.src_no, y.feed_no, encode(y.rec_hash, 'hex') AS hash " +
	"FROM {rkey} y WHERE y.cand_ref = o.ref ORDER BY y.rec_hash, y.feed_no LIMIT $2) x"

// underSQL reads the records that stand under an object of $1, at most $2 for each.
const underSQL = "SELECT o.ref, x.src_no, x.feed_no, x.hash FROM unnest($1::text[]) AS o(ref) CROSS JOIN LATERAL (SELECT k.src_no, k.feed_no, k.hash " +
	"FROM {obj} b JOIN {rref} r ON r.target_no = b.obj_no AND r.role = {IDENT} CROSS JOIN LATERAL (SELECT y.src_no, y.feed_no, encode(y.rec_hash, 'hex') AS hash FROM {rkey} y " +
	"WHERE y.src_no = r.src_no AND y.dataset_no = r.dataset_no AND y.key = r.key AND y.feed_no = r.def_no LIMIT 1) k WHERE b.ref = o.ref AND r.state = {FOUND} " +
	"ORDER BY k.hash LIMIT $2) x"

// Representatives implements ingest.Representing.
func (s *Store) Representatives(ctx context.Context, kg graph.KGID, objects []string, most int) (map[string][]ingest.Representative, error) {
	out := map[string][]ingest.Representative{}
	if len(objects) == 0 {
		return out, nil
	}
	err := s.read(ctx, func(tx *sql.Tx) error {
		var no int64
		err := tx.QueryRowContext(ctx, "SELECT "+catalogKGNo+" FROM "+catalogTable+" WHERE "+catalogKGID+" = $1", kg.String()).Scan(&no)
		if isNoRows(err) {
			return kernel.Errorf(graph.CodeKGNotFound, "KG %q is not there", kg.String())
		}
		if err != nil {
			return dbErr(err, "read the number of the KG")
		}
		sp := s.space(no)
		replacer := strings.NewReplacer("{obj}", sp.Ref(pgschema.TableObject), "{rref}", sp.Ref(pgschema.TableRecordRef), "{rkey}", sp.Ref(pgschema.TableRecordKey),
			"{IDENT}", roleIdent, "{FOUND}", stateFound)
		if err := readRepresentatives(ctx, tx, replacer.Replace(givenSQL), objects, most, out); err != nil {
			return err
		}
		var left []string
		for _, ref := range objects {
			if len(out[ref]) == 0 {
				left = append(left, ref)
			}
		}
		if len(left) == 0 {
			return nil
		}
		return readRepresentatives(ctx, tx, replacer.Replace(underSQL), left, most, out)
	})
	return out, err
}

func readRepresentatives(ctx context.Context, tx *sql.Tx, query string, objects []string, most int, into map[string][]ingest.Representative) error {
	rows, err := tx.QueryContext(ctx, query, textArray(objects), most)
	if err != nil {
		return dbErr(err, "read the representative records of objects")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ref, hash string
		var r ingest.Representative
		if err := rows.Scan(&ref, &r.SrcNo, &r.Feed, &hash); err != nil {
			return dbErr(err, "read a representative record")
		}
		if _, err := hex.Decode(r.Hash[:], []byte(hash)); err != nil {
			return dbErr(err, "read the hash of a representative record")
		}
		into[ref] = append(into[ref], r)
	}
	return dbErr(rows.Err(), "read the representative records of objects")
}
