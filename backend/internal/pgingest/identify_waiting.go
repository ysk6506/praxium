package pgingest

import (
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// seedWaitingKey is the function that gives the condition seed leaves a reference out by (waitingKey); a test sets it to one that gives none,
// so that the identification reads every reference that is not solved, as it did before ADR-0234, and the two are held to each other.
var seedWaitingKey = (*identRun).waitingKey

// waitingKey is the condition on a row of the references (the alias is given) that says the reference waits for the end key that no
// reference of the To side gives (ADR-0234): it is the end of a link that a key of the To side finds (the definitions the run was told
// of, ingest.IdentifyStart.KeyLinks), it is unresolved (and no link, held or lost claim), and no reference of the To side of the same source and definition has
// its key with an object. What it waits for is such a reference: the record that gives it is a record of the run that has it, and the
// expansion reads the records that wait for the key of an end that a record of the run gives (rule key_new), so the reference needs no
// place among the starting records of the runs that give no such end. The index of the keys of the references (role, definition, key) is the
// index of what is waited for. It is empty when the run was told of no definition.
func (r *identRun) waitingKey(alias string) string {
	if len(r.st.KeyLinks) == 0 {
		return ""
	}
	var srcs, defs []string
	for _, k := range r.st.KeyLinks {
		srcs, defs = append(srcs, strconv.FormatInt(k.SrcNo, 10)), append(defs, strconv.Itoa(k.Defs))
	}
	a := alias + "."
	return "(" + a + "role = " + strconv.Itoa(int(pgschema.RefRoleLinkFrom)) + " AND " + a + "state = " + strconv.Itoa(int(pgschema.RefUnresolved)) +
		" AND " + a + "target_no IS NULL AND " + a + "lookup_hash IS NOT NULL AND EXISTS (SELECT 1 FROM unnest('{" + strings.Join(srcs, ",") + "}'::int[], '{" +
		strings.Join(defs, ",") + "}'::int[]) AS d(src_no, defs) WHERE d.src_no = " + a + "src_no AND " + a + "def_no < d.defs) AND NOT EXISTS (SELECT 1 FROM " +
		r.t(pgschema.TableRecordRef) + " y WHERE y.role = " + strconv.Itoa(int(pgschema.RefRoleLinkTo)) + " AND y.def_no = " + a + "def_no AND y.lookup_hash = " +
		a + "lookup_hash AND y.src_no = " + a + "src_no AND y.target_no IS NOT NULL))"
}
