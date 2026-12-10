package pgstoreapply

import (
	"bytes"
	"context"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"testing"
)

// The hash of an identifier row and of a key row, made by the expressions of SQL, are those of the Go functions, for
// texts that are empty, plain, long and not Latin.
//
// [REQ-726]
func TestSapRowHashExpressionsGiveTheValuesOfTheGoFunctions(t *testing.T) {
	_, admin := pgstorerig.SxOpen(t)
	long := string(bytes.Repeat([]byte("abc"), 200))
	for _, c := range [][3]string{{"is.serial", "SN-1", ""}, {"", "", ""}, {"is.name", "서버-01 \U0001F600", "scope"}, {"s", long, long}, {"é", "ß", "日本語"}} {
		want := pgschema.IdentRowHash(c[0], c[1], c[2])
		var got []byte
		q := `SELECT ` + pgschema.IdentRowHashExpr("x") + ` FROM (SELECT $1::text AS scheme, $2::text AS value, $3::text AS scope) x`
		if err := admin.QueryRowContext(context.Background(), q, c[0], c[1], c[2]).Scan(&got); err != nil {
			t.Fatalf("identifier hash of %q: %v", c, err)
		}
		if !bytes.Equal(got, want[:]) {
			t.Fatalf("identifier hash of %.20q: SQL %x, Go %x", c, got, want)
		}
	}
	sig := bytes.Repeat([]byte{0xAB}, pgschema.KeyHashSigSize)
	for _, c := range []struct {
		typeNo int16
		ctx    int64
	}{{0, 0}, {7, 1}, {32767, 1 << 40}} {
		want, err := pgschema.KeyRowHash(c.typeNo, c.ctx, sig)
		pgstorerig.NoErr(t, "key hash", err)
		var got []byte
		q := `SELECT ` + pgschema.KeyRowHashExpr("x") + ` FROM (SELECT $1::smallint AS type_no, $2::bigint AS ctx_no, $3::bytea AS sig_hash) x`
		pgstorerig.NoErr(t, "key hash in SQL", admin.QueryRowContext(context.Background(), q, c.typeNo, c.ctx, sig).Scan(&got))
		if !bytes.Equal(got, want[:]) {
			t.Fatalf("key hash of %+v: SQL %x, Go %x", c, got, want)
		}
	}
}
