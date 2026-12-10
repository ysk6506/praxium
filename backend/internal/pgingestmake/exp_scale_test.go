package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"slices"
	"strings"
	"testing"
)

// the numbers of the records follow the records that were made and not what the rules looked at: a rule that was turned away from a
// record that was there has not used a number of it
// [REQ-899] [REQ-957]
func TestExpTheNumbersOfTheRecordsOfARunAreAsManyAsTheRecordsWhateverTheRulesLookedAt(t *testing.T) {
	var last [2]int
	for i, m := range []int{40, 120} {
		s, l := pgingestrig.ExpShared(t, m)
		if _, err := ingest.RunExpand(s.E.Ctx, s.E.St, l, ingest.ExpandStart{Rows: 20, Cards: pgingestrig.ExpCards(), Feeds: pgingestrig.ExpFeeds(s)}); err != nil {
			t.Fatal(err)
		}
		n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_record`, s.Ref.KGNo))
		hi := s.E.Count(t, fmt.Sprintf(`SELECT max(rid) FROM "s_%d".calc_record`, s.Ref.KGNo))
		if hi != n {
			t.Errorf("%d records, and the last number is %d", n, hi)
		}
		last[i] = hi
		if place, err := s.E.St.ExpandPlace(s.E.Ctx, l); err != nil || !place.Done() {
			t.Errorf("%+v %v", place, err)
		} else if place.Unit > 8*(n/20+2) {
			t.Errorf("%d units for %d records and a unit of twenty", place.Unit, n)
		}
	}
	if last[1] > 4*last[0] {
		t.Errorf("the last number of a record is %d for 40 and %d for 120: more than three times as many", last[0], last[1])
	}
}

// the keys the expansion has read are kept by the run and not by the statement: a rule that was left out leaves its keys unread (its own
// kind) and a key that two units have is read by the first of them
// [REQ-899] [REQ-957]
func TestExpAKeyThatTwoUnitsHaveIsReadByTheFirstOfThemAndByNoOtherAndTheKeysAreOfTheRun(t *testing.T) {
	const m = 40
	keysOf := func(size int) ([]string, ingest.ExpandCounts) {
		s, l := pgingestrig.ExpShared(t, m)
		counts, err := ingest.RunExpand(s.E.Ctx, s.E.St, l, ingest.ExpandStart{Rows: size, Cards: pgingestrig.ExpCards(), Feeds: pgingestrig.ExpFeeds(s)})
		if err != nil {
			t.Fatal(err)
		}
		return pgingestrig.ExpList(s.E, t, fmt.Sprintf(`SELECT %s::text || ':' || count(*)::text FROM "s_%d".%s GROUP BY %s ORDER BY %s`, pgschema.ColKind, s.Ref.KGNo, pgschema.TableCalcXKey, pgschema.ColKind, pgschema.ColKind)), counts
	}
	// one key of each kind of sharing that the records have: the end key m records had, the one m records give, the three objects the records
	// are bound to, the m + 4 objects that links end at (the ends of the m links, and the ends of the objects the records are bound to),
	// and the identifier m records claim
	want := []string{"1:1", "2:1", "3:3", fmt.Sprintf("5:%d", m+4), "6:1"}
	small, counts := keysOf(7)
	if !slices.Equal(small, want) || counts.KeyRecords != 2*m {
		t.Errorf("the keys that were read by units of seven records, by kind: %v, wanted %v (%+v)", small, want, counts)
	}
	// the same keys when one unit holds every record: a key is read once, whatever the units are
	if big, _ := keysOf(100 * m); !slices.Equal(big, small) {
		t.Errorf("the keys that one unit read, by kind: %v, and units of seven: %v", big, small)
	}
	if !strings.Contains(strings.Join(pgschema.ComputeTables(), ","), pgschema.TableCalcXKey) {
		t.Errorf("the keys are not emptied with the tables of the computation")
	}
}
