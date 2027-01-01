package pgingest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// heldPlanHash is the 16 bytes the world keeps for a text, as SQL writes them too.
func heldPlanHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return `\x` + hex.EncodeToString(sum[:16])
}

// heldPlanRead runs the statement that looks for the two values of a strong key in a KG of n objects, each with a record, a key and a line of the index, where the
// object o-1 holds a second record with another value of the key, and gives what it read. The decisions of same name the first five pairs of objects, by the id, a
// representative record and a key.
func heldPlanRead(t *testing.T, n int) map[string]*idnRead {
	t.Helper()
	s := rdfNew(t, pgiPlan(t, rclSourceA, rclMappingA))
	f := &stlFix{s: s}
	src, ds := s.ref.SrcNo, s.rdfNo("ds_sv")
	ident := pgschema.RefRoleIdentity
	const hash = `substring(sha256(convert_to(%s, 'UTF8')) from 1 for 16)`
	s.e.exec(t, f.stlQ(`INSERT INTO {k}.object (obj_no, ref, type_no, name, min_grade, seq_from) SELECT i, 'o-' || i, 1, 'o', 0, 1 FROM generate_series(1, $1::int) i`), n)
	// the record n+1 is the second one of the object 1
	s.e.exec(t, f.stlQ(fmt.Sprintf(`INSERT INTO {k}.record_ref (src_no, dataset_no, key, role, def_no, sub, target_no, state) SELECT $1, $2, 'k' || i, %d, 0, 0,
		CASE WHEN i > $3::int THEN 1 ELSE i END, %d FROM generate_series(1, $3::int + 1) i`, ident, pgschema.RefResolved)), src, ds, n)
	s.e.exec(t, f.stlQ(`INSERT INTO {k}.record_key (src_no, dataset_no, key, feed_no, key_ord, type_no, sig_hash, cand_ref, ctx_no, rec_hash)
		SELECT $1, $2, 'k' || i, 0, 0, 1, `+fmt.Sprintf(hash, "'s' || i")+`, 'o-' || i, 0, `+fmt.Sprintf(hash, "'r' || i")+` FROM generate_series(1, $3::int + 1) i`), src, ds, n)
	s.e.exec(t, f.stlQ(`INSERT INTO {k}.object_key (type_no, ctx_no, sig_hash, obj_no, bound_seq) SELECT 1, 0, `+fmt.Sprintf(hash, "'s' || i")+`,
		CASE WHEN i > $1::int THEN 1 ELSE i END, 1 FROM generate_series(1, $1::int + 1) i`), n)
	for _, table := range []string{pgschema.TableObject, pgschema.TableRecordRef, pgschema.TableRecordKey, pgschema.TableObjectKey} {
		s.e.exec(t, fmt.Sprintf(`ANALYZE "s_%d"."%s"`, s.ref.KGNo, table))
	}

	var rows []identRow
	for i := 1; i <= 9; i += 2 {
		side := func(i int) identSide {
			return identSide{Object: "o-" + strconv.Itoa(i), Records: []identRep{{Hash: heldPlanHash("r" + strconv.Itoa(i))[2:]}},
				Keys: []string{heldPlanHash("s" + strconv.Itoa(i))[2:]}}
		}
		rows = append(rows, identRow{Type: 1, Same: true, Hash: "h", Sides: [2]identSide{side(i), side(i + 1)}})
	}
	query := f.stlQ(strings.NewReplacer("{rkey}", "{k}.record_key", "{okey}", "{k}.object_key", "{obj}", "{k}.object", "{rref}", "{k}.record_ref",
		"{IDENT}", strconv.Itoa(int(ident))).Replace(heldSQL))
	number := func(v any) string { return textArray([]string{fmt.Sprint(v)}) }
	args := append(sideArrays(rows), number(src), number(0), number(0), number(0))

	p := &idnPlans{most: map[string]*idnRead{}}
	if err := s.e.pool.Tx(context.Background(), roleBulk, false, func(tx *sql.Tx) error {
		// the statement does find the two values: the object o-1 by the first row
		var ref string
		var typ, model, row int
		if err := tx.QueryRow(query, args...).Scan(&ref, &typ, &model, &row); err != nil || ref != "o-1" || row != 0 {
			return fmt.Errorf("the object with two values: %q of the row %d, %v", ref, row, err)
		}
		p.idnHook(tx, "find the two values of a strong key of one object", query, args)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return p.most
}

// The two values of a strong key that an object holds are looked for under the objects the rows of same name (ADR-0266 decision 2.4): the statement finds the records
// by the indexes of the copy of the keys and of the references, so what it reads of the registry does not grow with the KG.
//
// [REQ-986]
func TestStlLookingForTheTwoValuesOfAStrongKeyReadsWhatTheDecisionsNameAndNotTheRestOfTheKG(t *testing.T) {
	small, large := heldPlanRead(t, 2000), heldPlanRead(t, 6000)
	// five rows name ten objects of one record each (and o-1 has one more): some tens of rows of each table, whatever the KG holds
	idnCheckReads(t, small, large, 100, 1.5)
}
