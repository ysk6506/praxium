package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"sort"
	"strings"
	"testing"
)

// rclLink is a row of stage_link as the tests compare them: by the id, without the number the run gave the link.
type rclLink struct {
	Ref, Src, Dst, Grade, Basis, Doc, SourceRefs, Content, Row string
	Type                                                       int
	No                                                         int64
}

func (l rclLink) rclText() string {
	return fmt.Sprintf("%s type=%d %s>%s grade=%s basis=%s doc=%s refs=%s content=%s row=%s", l.Ref, l.Type, l.Src, l.Dst, l.Grade, l.Basis, l.Doc, l.SourceRefs, l.Content, l.Row)
}

// rclStaged reads what the computation of the links made, by the id of the link.
func rclStaged(s *pgingestrig.RdfSetup, t *testing.T) map[string]rclLink {
	t.Helper()
	k := s.Ref.KGNo
	rows, err := s.E.Admin.QueryContext(s.E.Ctx, fmt.Sprintf(`SELECT l.link_no, l.ref, l.type_no, COALESCE(so.ref, sn.ref, ''), COALESCE(d.ref, dn.ref, ''), l.grade, l.basis, l.doc::text, l.source_refs::text,
		encode(l.content_hash, 'hex'), encode(l.row_hash, 'hex') FROM "s_%[1]d".stage_link l
		LEFT JOIN "s_%[1]d".object so ON so.obj_no = l.src LEFT JOIN "s_%[1]d".calc_newobj sn ON sn.obj_no = l.src
		LEFT JOIN "s_%[1]d".object d ON d.obj_no = l.dst LEFT JOIN "s_%[1]d".calc_newobj dn ON dn.obj_no = l.dst`, k))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]rclLink{}
	for rows.Next() {
		var l rclLink
		if err := rows.Scan(&l.No, &l.Ref, &l.Type, &l.Src, &l.Dst, &l.Grade, &l.Basis, &l.Doc, &l.SourceRefs, &l.Content, &l.Row); err != nil {
			t.Fatal(err)
		}
		out[l.Ref] = l
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// rclText is the whole of what the computation made, without the numbers, in the order of the ids.
func rclText(m map[string]rclLink) string {
	var lines []string
	for _, l := range m {
		lines = append(lines, l.rclText())
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// rclKinds are the problems of the links the old pipeline reports, by its names: the new flow gives the third one as source_conflict, a
// reason that begins with "the link " (ADR-0122).
var rclKinds = []string{pgschema.ProblemLinkTarget, pgschema.ProblemLinkAmbiguous, ingest.ProblemLinkConflict}

// rclConflictReason is how the reason of a conflict of a link begins.
const rclConflictReason = "the link "

// rclProblems reads the problems of the records of the kinds the computation of the links makes, as kind/dataset/key, with the name the
// old pipeline gives the conflict of a link.
func rclProblems(s *pgingestrig.RdfSetup, t *testing.T) []string {
	t.Helper()
	k := s.Ref.KGNo
	return pgingestrig.ExpList(s.E, t, fmt.Sprintf(`SELECT CASE WHEN p.kind = '%[3]s' THEN '%[4]s' ELSE p.kind END || '/' || d.dataset_id || '/' || c.key FROM "s_%[1]d".calc_problem p
		JOIN "s_%[1]d".calc_record c ON c.rid = p.rid JOIN source_dataset d ON d.dataset_no = c.dataset_no
		WHERE p.kind IN ('%[2]s', '%[5]s') OR (p.kind = '%[3]s' AND p.reason LIKE '%[6]s%%') ORDER BY 1`,
		k, rclKinds[0], pgschema.ProblemSourceConflict, rclKinds[2], rclKinds[1], rclConflictReason))
}

// rclRefs reads the references of the ends of the links of the run, as dataset/key/role/state/target, where the target of a link is its id.
func rclRefs(s *pgingestrig.RdfSetup, t *testing.T) []string {
	t.Helper()
	k := s.Ref.KGNo
	return pgingestrig.ExpList(s.E, t, fmt.Sprintf(`SELECT d.dataset_id || '/' || c.key || '/' || r.role || '/' || r.state || '/' || COALESCE(l.ref, o.ref, n.ref, '-') FROM "s_%[1]d".calc_ref r
		JOIN "s_%[1]d".calc_record c ON c.rid = r.rid JOIN source_dataset d ON d.dataset_no = c.dataset_no
		LEFT JOIN "s_%[1]d".stage_link l ON r.role = %[2]d AND l.link_no = r.target_no
		LEFT JOIN "s_%[1]d".object o ON r.role = %[3]d AND o.obj_no = r.target_no LEFT JOIN "s_%[1]d".calc_newobj n ON r.role = %[3]d AND n.obj_no = r.target_no
		WHERE r.role IN (%[2]d, %[3]d) ORDER BY 1`, k, pgschema.RefRoleLinkFrom, pgschema.RefRoleLinkTo))
}

// rclTagIdentity is the mapping of the first source with a rack that is known by its tag, so that two records of one tag are one object.
func rclTagIdentity() string {
	m := strings.Replace(pgingestrig.RclMappingA, `{"attribute":"asset_tag","column":"rack_id"}`, `{"attribute":"asset_tag","column":"tag"}`, 1)
	return strings.Replace(m, `{"property":"asset_tag","column":"rack_id"}`, `{"property":"asset_tag","column":"tag"}`, 1)
}
