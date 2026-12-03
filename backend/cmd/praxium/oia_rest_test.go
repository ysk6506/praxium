package main

import (
	"database/sql"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// A server behind the definitions a KG writes with (here: the KG moved to a set D-1 whose organisation property the shape has, and the
// server holds the standard model, as after a program was taken back) reads the KG through REST and skips the value of the attribute
// it does not know; its start leaves the KG as it is and says why in the log (ADR-0149).
//
// [REQ-791] [REQ-685]
func TestOiaAServerBehindTheKGReadsItThroughRESTSkippingWhatItDoesNotKnow(t *testing.T) {
	truth := writeWorld(t)
	dsn := pgstore.NewTestDatabase(t)
	_, stop, _ := servePG(t, dsn, "-dev-truth", truth)
	stop()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var kgID string
	var kgNo int64
	if err := db.QueryRow(`SELECT kg_id, kg_no FROM kg_catalog WHERE kg_id IS NOT NULL ORDER BY kg_no LIMIT 1`).Scan(&kgID, &kgNo); err != nil {
		t.Fatal(err)
	}
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	server, ok := reg.ObjectTypeByName("PhysicalServer")
	if !ok {
		t.Fatal("no PhysicalServer")
	}
	attr := strconv.Itoa(model.OrgNumberBase + 41)
	table := pgschema.Qualified(pgschema.SchemaName(kgNo), pgschema.TypeTable(server.TypeNo))
	var ref string
	if err := db.QueryRow(`UPDATE `+table+` SET doc = doc || jsonb_build_object($1::text, '{"v": "team-oia-hidden", "g": "fact", "b": "configured"}'::jsonb)
		WHERE obj_no = (SELECT min(obj_no) FROM `+table+`) RETURNING ref`, attr).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE kg_schema_state SET registry_hash = 'other', manifest = jsonb_set(manifest, '{types}', (SELECT jsonb_agg(CASE WHEN t->>'type_no' = $2
			THEN jsonb_set(t, '{docs}', (t->'docs') || jsonb_build_array(jsonb_build_object('attr_no', $3::int, 'kind', 'string'))) ELSE t END ORDER BY i)
			FROM jsonb_array_elements(manifest->'types') WITH ORDINALITY AS a(t, i))) WHERE kg_id = $1`,
		`INSERT INTO kg_definition_event (kg_id, ordinal, definition_set_no, definition_set_hash, model_hash, from_seq, generation, cause, at)
			SELECT $1, 1, 1, decode(repeat('ab', 32), 'hex'), decode(repeat('cd', 32), 'hex'), 1, 1, 'follow', now() WHERE $2::text <> '' AND $3::int > 0`,
	} {
		if _, err := db.Exec(q, kgID, strconv.Itoa(server.TypeNo), model.OrgNumberBase+41); err != nil {
			t.Fatal(err)
		}
	}
	client, _, logged := servePG(t, dsn)
	code, out, errOut := client("query", "get", "--include", "attributes", ref)
	if code != 0 || !strings.Contains(out, ref) || strings.Contains(out, "team-oia-hidden") {
		t.Fatalf("the read of the server behind: %d\n%s%s\n%s", code, out, errOut, logged())
	}
	if text := logged(); !strings.Contains(text, "left the storage schema") || !strings.Contains(text, pgstore.ReasonServerBehind) {
		t.Fatalf("the start does not say it left the KG and why: %s", text)
	}
}
