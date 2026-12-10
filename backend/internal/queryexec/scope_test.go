package queryexec

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the row scope (ADR-0204, REQ-165): a caller whose grants cut the objects it reads by the values of scope keys reads the scoped set of the
// query schema, and nothing it may not read is in what it gets: not as a row, a count, a link, a neighbour, a path, an error or what a function of its own
// saw. Names start with sc so that they never meet a name of another test file.

const (
	scTeam = model.OrgNumberBase
	scZone = model.OrgNumberBase + 1
)

// scModel is the model of the tests with two scope keys on the machine (so on the server below it) and a rack, which has none.
func scModel(t *testing.T) pgstore.SchemaModel {
	t.Helper()
	return fxModelWith(t, func(d *model.Definitions) {
		team := fxProp(t, "pr.machine.team", "org.team", scTeam, "vt.string", model.ChangeSlow)
		team.Namespace, team.ScopeKey = model.NamespaceOrg, true
		zone := fxProp(t, "pr.machine.zone", "org.zone", scZone, "vt.string", model.ChangeSlow)
		zone.Namespace, zone.ScopeKey = model.NamespaceOrg, true
		d.ObjectTypes[0].Properties = append(d.ObjectTypes[0].Properties, team, zone)
		d.ObjectTypes = append(d.ObjectTypes, model.ObjectType{ID: fxID[model.ObjectTypeKind](t, "ot.rack"), TypeNo: 3, Name: "Rack", Namespace: model.NamespaceStd,
			Layer: model.LayerHardware, Status: model.StatusActive, Traits: []model.TraitID{fxID[model.TraitKind](t, "tr.common")}})
	})
}

func scDoc(serial, team, zone string) string {
	extra := []string{}
	if team != "" {
		extra = append(extra, fmt.Sprintf(`"%d": %s`, scTeam, fxEntry(`"`+team+`"`)))
	}
	if zone != "" {
		extra = append(extra, fmt.Sprintf(`"%d": %s`, scZone, fxEntry(`"`+zone+`"`)))
	}
	return fxDoc(serial, extra...)
}

// scWorld is the database with KG 1 of the model above: machines 11 and 12 of team a, 13 of team b whose serial is not a number, 14 of no team; servers
// 15 of team a and 16 of team b; and a rack 21. Links join 11 to 12, 11 to 13, 12 to 15, 15 to 16 and 12 to 14.
func scWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, worldOpts{model: scModel})
	w.row(1, 11, 1, 1, scDoc("101", "a", "z1"))
	w.row(1, 12, 1, 1, scDoc("102", "a", "z2"))
	w.row(1, 13, 1, 1, scDoc("boom", "b", "z1"))
	w.row(1, 14, 1, 1, scDoc("114", "", ""))
	w.row(1, 15, 2, 1, scDoc("115", "a", "z1"))
	w.row(1, 16, 2, 1, scDoc("116", "b", "z2"))
	w.row(1, 21, 3, 1, fxDoc("rack"))
	for _, e := range [][2]int{{11, 12}, {11, 13}, {12, 15}, {15, 16}, {12, 14}} {
		w.link(1, "RUNS_ON", e[0], e[1], 1)
	}
	return w
}

// scRules is a row scope of the rules.
func scRules(t *testing.T, w *world, rules ...model.ScopeRule) *model.RowScope {
	t.Helper()
	return model.NewRowScope(w.kg1Registry(t), rules)
}

func (w *world) kg1Registry(t *testing.T) *model.Registry {
	t.Helper()
	return scModel(t).Registry
}

func teamRule(values ...string) model.ScopeRule {
	return model.ScopeRule{Conditions: map[string][]string{"org.team": values}}
}

// scAsk runs a free-form query as a person whose rows are cut by the scope, at the grade.
func (w *world) scAsk(scope *model.RowScope, q string, args ...any) (*Result, error) {
	return w.exec.Run(context.Background(), Request{Caller: person("alice"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, Scope: scope, SQL: q, Args: args})
}

func scIDs(t *testing.T, r *Result, err error) []string {
	t.Helper()
	if err != nil {
		t.Fatalf("the query failed: %v", err)
	}
	out := r.strings(0)
	slices.Sort(out)
	return out
}

// [REQ-165] A caller whose rules say team a reads the machines and the servers of team a, and no row of another team or of none.
func TestScopedCallerReadsTheRowsOfItsTeamOnly(t *testing.T) {
	w := scWorld(t)
	team := scRules(t, w, teamRule("a"))
	for _, c := range []struct {
		name, sql string
		want      []string
	}{
		{"the machine view has the servers below it", `SELECT id FROM machine ORDER BY id`, []string{"11", "12", "15"}},
		{"the server view", `SELECT id FROM server ORDER BY id`, []string{"15"}},
		{"the view of every object", `SELECT id FROM object ORDER BY id`, []string{"11", "12", "15"}},
		{"a count is the count of what is read", `SELECT count(*)::text FROM machine`, []string{"3"}},
		{"the attributes of the rows", `SELECT DISTINCT id FROM attribute ORDER BY id`, []string{"11", "12", "15"}},
		{"one object by its number", `SELECT (object_detail(13)->>'id') FROM machine WHERE id = 11`, []string{"<nil>"}},
		{"a hidden object is not found by its name", `SELECT id FROM object WHERE name = 'obj13'`, nil},
		{"a hidden object is not found by a name that does not match", `SELECT id FROM machine WHERE serial = 'boom'`, nil},
		{"the rack has no scope key and no rule covers it", `SELECT id FROM rack`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := w.scAsk(team, c.sql)
			if got := scIDs(t, r, err); !slices.Equal(got, c.want) {
				t.Errorf("%s: got %v, want %v", c.sql, got, c.want)
			}
		})
	}
}

// [REQ-165] The rules of a caller are a union of grants, and the conditions of one grant must all hold.
func TestScopedRulesAreAUnionOfGrantsAndAnAndOfConditions(t *testing.T) {
	w := scWorld(t)
	both := model.ScopeRule{Conditions: map[string][]string{"org.team": {"a"}, "org.zone": {"z1"}}}
	other := model.ScopeRule{Conditions: map[string][]string{"org.team": {"b"}, "org.zone": {"z2"}}}
	rackOf := model.ScopeRule{Types: []model.ScopeSelector{{Kind: "type", Ref: "Rack"}}}
	for _, c := range []struct {
		name  string
		rules []model.ScopeRule
		sql   string
		want  []string
	}{
		{"and", []model.ScopeRule{both}, `SELECT id FROM machine ORDER BY id`, []string{"11", "15"}},
		{"or between grants", []model.ScopeRule{both, other}, `SELECT id FROM machine ORDER BY id`, []string{"11", "15", "16"}},
		{"a grant of a type with no key covers it whole", []model.ScopeRule{teamRule("a"), rackOf}, `SELECT id FROM rack ORDER BY id`, []string{"21"}},
		{"a grant of a type with no key covers no machine", []model.ScopeRule{rackOf}, `SELECT id FROM machine`, nil},
		{"a type that has no such key is not covered by it", []model.ScopeRule{{Types: []model.ScopeSelector{{Kind: "type", Ref: "Rack"}}, Conditions: map[string][]string{"org.team": {"a"}}}},
			`SELECT id FROM rack`, nil},
		{"a type below the type of a grant is covered", []model.ScopeRule{{Types: []model.ScopeSelector{{Kind: "type", Ref: "Machine"}}, Conditions: map[string][]string{"org.team": {"a"}}}},
			`SELECT id FROM server`, []string{"15"}},
		{"a whole grant of the type covers every row, with a key or not", []model.ScopeRule{{Types: []model.ScopeSelector{{Kind: "type", Ref: "Machine"}}}},
			`SELECT id FROM machine ORDER BY id`, []string{"1", "11", "12", "13", "14", "15", "16", "2", "3"}},
		{"no rule reads nothing", nil, `SELECT id FROM object`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := w.scAsk(scRules(t, w, c.rules...), c.sql)
			if got := scIDs(t, r, err); !slices.Equal(got, c.want) {
				t.Errorf("%s: got %v, want %v", c.sql, got, c.want)
			}
		})
	}
}

// [REQ-165] A link is there for the caller only when both of the objects it joins are; a link at a hidden object says nothing of the object.
func TestAScopedCallerSeesALinkOnlyBetweenTwoRowsItReads(t *testing.T) {
	w := scWorld(t)
	team := scRules(t, w, teamRule("a"))
	r, err := w.scAsk(team, `SELECT src::text || '>' || dst::text FROM runs_on ORDER BY 1`)
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"11>12", "12>15"}) {
		t.Errorf("the links the caller reads: %v", got)
	}
	r, err = w.scAsk(team, `SELECT count(*)::text FROM link`)
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"2"}) {
		t.Errorf("the count of the links: %v", got)
	}
	// the neighbours: what is at the far end of the links of an object that the caller reads
	r, err = w.scAsk(team, `SELECT l.dst::text FROM runs_on l WHERE l.src = 11`)
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"12"}) {
		t.Errorf("the neighbours of 11: %v", got)
	}
	r, err = w.scAsk(team, `SELECT l.dst::text FROM runs_on l WHERE l.src = 15`)
	if got := scIDs(t, r, err); len(got) != 0 {
		t.Errorf("a link to a hidden object has no far end: %v", got)
	}
	// the set that can be reached
	r, err = w.scAsk(team, `SELECT id::text FROM reachable(11, ARRAY['runs_on'], 'out')`)
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"12", "15"}) {
		t.Errorf("reachable from 11: %v", got)
	}
	r, err = w.scAsk(team, `SELECT id::text FROM reachable(11, ARRAY['runs_on'], 'both')`)
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"12", "15"}) {
		t.Errorf("reachable both ways from 11: %v", got)
	}
	r, err = w.scAsk(team, `SELECT count(*)::text FROM shortest_path(11, 16, ARRAY['runs_on'], 'out')`)
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"0"}) {
		t.Errorf("a path to a hidden object: %v", got)
	}
	r, err = w.scAsk(team, `SELECT id::text FROM reachable(13, ARRAY['runs_on'], 'both')`)
	if got := scIDs(t, r, err); len(got) != 0 {
		t.Errorf("reachable from a hidden object: %v", got)
	}
	// a caller who reads every row sees all of them: the usual set is what it was
	r, err = w.ask(model.SensitivityOpen, `SELECT id::text FROM reachable(11, ARRAY['runs_on'], 'out')`)
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"12", "13", "14", "15", "16"}) {
		t.Errorf("reachable by a caller with no scope: %v", got)
	}
}

// [REQ-165] The functions of the past, the changes and the identifiers are cut too, at the head, in the set for a large apply and for a read pinned to a point.
func TestAScopedCallerIsCutInThePastAndInTheLargeApply(t *testing.T) {
	w := scWorld(t)
	w.run(fmt.Sprintf(`INSERT INTO %s (change_seq, kind, source_id, apply_id, chunk_no, chunk_count, ingest_seq, attempt, applied_at, objects, links) VALUES (2, 'x', 's', 'a', 1, 1, 2, 1, now(), 2, 0)`, w.tbl(1, pgschema.TableChangeBatch)))
	for _, no := range []int{11, 13} {
		w.run(fmt.Sprintf(`INSERT INTO %s (change_seq, entity_kind, entity_no, change_kind, ord) VALUES (2, %d, $1::bigint, %d, $1::bigint)`, w.tbl(1, pgschema.TableChangeEntry),
			pgschema.EntityKindObject, pgschema.ChangeKindAdded), no)
		w.run(fmt.Sprintf(`INSERT INTO %s (obj_no, scheme, value, scope, seq_from) VALUES ($1::bigint, 'serial', 'id-'||$1::bigint::text, '', 1)`, w.tbl(1, pgschema.TableObjectIdentifier)), no)
	}
	team := scRules(t, w, teamRule("a"))
	for _, mode := range []string{"the head", "a large apply"} {
		if mode == "a large apply" {
			w.head(1, 9, 5)
		}
		for _, c := range []struct {
			sql  string
			want []string
		}{
			{`SELECT id::text FROM machine_at(3) ORDER BY 1`, []string{"11", "12", "15"}},
			{`SELECT entity_id::text FROM change`, []string{"11"}},
			{`SELECT id::text FROM identifier`, []string{"11"}},
			{`SELECT id::text FROM machine ORDER BY 1`, []string{"11", "12", "15"}},
		} {
			r, err := w.scAsk(team, c.sql)
			if got := scIDs(t, r, err); !slices.Equal(got, c.want) {
				t.Errorf("%s: %s: got %v, want %v", mode, c.sql, got, c.want)
			}
		}
	}
	// pinned to a point the history holds
	r, err := w.exec.Run(context.Background(), Request{Caller: person("alice"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, Scope: team,
		SQL: `SELECT id::text FROM machine ORDER BY 1`, ReadAt: 3})
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"11", "12", "15"}) {
		t.Errorf("a pinned read: %v", got)
	}
}

// [REQ-165] An attack on the scope: a condition that fails on a hidden row, a function that watches the rows it is called with, the plan, the other set, the setting.
func TestScopedCallerCannotLearnWhatItMayNotRead(t *testing.T) {
	w := scWorld(t)
	team := scRules(t, w, teamRule("a"))

	// 1. a condition that fails on the row of another team: the serial of machine 13 is no number. A caller with no scope meets the error, which is the oracle
	// a view that cuts the rows after the condition would give; the scoped caller meets none.
	if _, err := w.ask(model.SensitivityOpen, `SELECT id FROM machine WHERE serial::int > 0`); err == nil {
		t.Fatal("the control is no control: a caller with no scope does not meet the row that fails")
	}
	r, err := w.scAsk(team, `SELECT id::text FROM machine WHERE serial::int > 0 ORDER BY 1`)
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"11", "12", "15"}) {
		t.Errorf("a condition that fails on a hidden row: %v", got)
	}
	r, err = w.scAsk(team, `SELECT id::text FROM machine WHERE 1.0 / (id - 13) <> 0 ORDER BY 1`)
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"11", "12", "15"}) {
		t.Errorf("a division by zero on a hidden row: %v", got)
	}
	r, err = w.scAsk(team, `SELECT id::text FROM attribute WHERE CASE WHEN name = 'serial' THEN (value #>> '{}')::int END > 0 ORDER BY 1`)
	if got := scIDs(t, r, err); !slices.Equal(got, []string{"11", "12", "15"}) {
		t.Errorf("a condition on the attributes: %v", got)
	}

	// 2. a function of the caller's own that is called with every row it is given, with the cost of one that the planner runs first. The transaction is read
	// only, so the function reports by an error: it fails when it is given a value that only a hidden row has.
	w.run(`CREATE SCHEMA scprobe`)
	w.run(`CREATE FUNCTION scprobe.see(j text) RETURNS boolean LANGUAGE plpgsql COST 0.0001 SECURITY DEFINER SET search_path = pg_catalog
		AS $f$ BEGIN IF j IN ('boom', 'obj13', 'obj14', 'obj16', 'obj21', '114', '116', '13', '14', '16', '21', '1', '2', '3', 'obj1', 'obj2', 'obj3', 'SN-NEW', 'SN-OPEN', 'SN-LATE', 'rack')
			OR j LIKE '%13%' OR j LIKE '%14%' OR j LIKE '%16%' THEN RAISE EXCEPTION 'saw %', j; END IF; RETURN true; END $f$`)
	w.run(`CREATE FUNCTION scprobe.watch(j text) RETURNS boolean LANGUAGE plpgsql COST 0.0001 SECURITY DEFINER SET search_path = pg_catalog
		AS $f$ BEGIN IF j = '101' THEN RAISE EXCEPTION 'saw %', j; END IF; RETURN true; END $f$`)
	for _, g := range pgschema.QueryGrades() {
		w.run(`GRANT USAGE ON SCHEMA scprobe TO ` + pgschema.QuoteIdent(pgschema.QueryRoleName(w.token, 1, g)))
		w.run(`GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA scprobe TO ` + pgschema.QuoteIdent(pgschema.QueryRoleName(w.token, 1, g)))
	}
	// the control: the function does see a row that the caller reads
	if _, err := w.rawScoped(team, model.SensitivityOpen, `SELECT count(*) FROM machine WHERE scprobe.watch(serial)`); err == nil {
		t.Error("the control is no control: the function was not called with a row the caller reads")
	}
	for _, q := range []string{
		`SELECT count(*) FROM machine WHERE scprobe.see(serial)`,
		`SELECT count(*) FROM machine WHERE scprobe.see(name)`,
		`SELECT count(*) FROM server WHERE scprobe.see(serial)`,
		`SELECT count(*) FROM object WHERE scprobe.see(name)`,
		`SELECT count(*) FROM runs_on WHERE scprobe.see(src::text) AND scprobe.see(dst::text)`,
		`SELECT count(*) FROM (SELECT id FROM machine UNION ALL SELECT id FROM server) m WHERE scprobe.see(id::text)`,
		`SELECT count(*) FROM link WHERE scprobe.see(src::text || dst::text)`,
		`SELECT count(*) FROM machine_at(3) m WHERE scprobe.see(m.name)`,
		`SELECT count(*) FROM attribute WHERE scprobe.see(value #>> '{}')`,
		`SELECT count(*) FROM identifier WHERE scprobe.see(value)`,
	} {
		if _, err := w.rawScoped(team, model.SensitivityOpen, q); err != nil && strings.Contains(err.Error(), "saw") {
			t.Errorf("%s: a function of the caller saw a row it may not read: %v", q, err)
		} else if err != nil {
			t.Errorf("%s: %v", q, err)
		}
	}

	// 3. the plan holds what the database expects of each table before the scope cuts it: a caller whose rows are cut gets none
	if _, err := w.exec.Run(context.Background(), Request{Mode: ModeExplain, Caller: person("alice"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen,
		Scope: team, SQL: `SELECT id FROM machine`}); reasonOf2(err) != ReasonForbidden {
		t.Errorf("a plan for a caller whose rows are cut: %v", err)
	}

	// 4. the other set, the storage and the setting
	for name, q := range map[string]string{
		"the usual set by name":      `SELECT id FROM ` + pgschema.QuoteIdent(pgschema.QuerySchemaName(1, model.SensitivityOpen, false)) + `.machine`,
		"the scoped set of the KG 2": `SELECT id FROM ` + pgschema.QuoteIdent(pgschema.ScopedSchemaName(2, model.SensitivityOpen, false)) + `.machine`,
		"the storage":                `SELECT obj_no FROM ` + pgschema.Qualified(w.kg[1].Schema(), pgschema.TypeTable(1)),
		"set the scope":              `SET LOCAL praxium.row_scope = '{}'`,
		"set the scope by a call":    `SELECT set_config('praxium.row_scope', '{"1":[[null,null,null,null]]}', true)`,
		"reset the role":             `RESET ROLE`,
		"the scope as a value":       `SELECT current_setting('praxium.row_scope') || row_scope_whole()::text FROM machine WHERE false UNION ALL SELECT 'x' WHERE false; SELECT 1`,
	} {
		if r, err := w.scAsk(team, q); err == nil {
			t.Errorf("%s: the query was let through and gave %v", name, r.Rows)
		}
	}
	// 4b. the function that judges one object by its number may be called by a role (the rights to call a function in a view are those of its user). It is a
	// probe only if it says of an object number what the caller cannot read: it must say true for an object of the caller's rows and for no other, so an object
	// that the scope hides answers as a number that no object has.
	read, err := w.scAsk(team, `SELECT id::text FROM object ORDER BY 1`)
	readable := scIDs(t, read, err)
	for _, typeNo := range []int{1, 2} {
		q := fmt.Sprintf(`SELECT n::text FROM generate_series(1, 40) n WHERE row_scope_ok(n, %d) ORDER BY 1`, typeNo)
		r, err := w.rawScoped(team, model.SensitivityOpen, q)
		got := scIDs(t, r, err)
		for _, id := range got {
			if !slices.Contains(readable, id) {
				t.Errorf("the judgement of the type %d said true of %s, an object the caller does not read", typeNo, id)
			}
		}
		if len(got) == 0 {
			t.Errorf("the judgement of the type %d said true of no object of the team", typeNo)
		}
	}
	// 5. the same attacks through the database alone	// 5. the same attacks through the database alone, with no screen: the usual set is no place a scoped role may read, because the search path says where it reads
	// and the views that the scoped set has are all it has by name
	if r, err := w.rawScoped(team, model.SensitivityOpen, `SELECT count(*)::text FROM machine`); err != nil || r.Rows[0][0] != "3" {
		t.Errorf("a bare name is of the scoped set: %v %v", r, err)
	}
}

// [REQ-165] The usual set is what it was: a caller with no scope reads every row and the views have no condition of the scope.
func TestTheUsualSetHasNoTraceOfTheScope(t *testing.T) {
	w := scWorld(t)
	r, err := w.ask(model.SensitivityOpen, `SELECT id::text FROM machine ORDER BY 1`)
	if got := scIDs(t, r, err); len(got) != 9 {
		t.Errorf("a caller with no scope reads every machine and server: %v", got)
	}
	for _, g := range pgschema.QueryGrades() {
		def := w.text(`SELECT pg_get_viewdef(to_regclass($1))`, `"`+pgschema.QuerySchemaName(1, g, false)+`".machine`)
		if def == "" || strings.Contains(def, "row_scope") {
			t.Errorf("the usual view of the machine at %s has the scope in it, or is not there: %s", g, def)
		}
	}
	opts := w.text(`SELECT reloptions::text FROM pg_class WHERE oid = to_regclass($1)`, `"`+pgschema.ScopedSchemaName(1, model.SensitivityOpen, false)+`".machine`)
	if !strings.Contains(opts, "security_barrier=true") {
		t.Errorf("the scoped view of the machine is no security barrier: %q", opts)
	}
}

// [REQ-165] A KG whose model has no scope key has no scoped set, and a caller whose rows are cut is refused there and never reads the usual set.
func TestAScopedCallerIsRefusedWhereTheModelHasNoScopeKey(t *testing.T) {
	w := newWorld(t)
	scope := model.NewRowScope(scModel(t).Registry, []model.ScopeRule{teamRule("a")})
	r, err := w.exec.Run(context.Background(), Request{Caller: person("alice"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, Scope: scope,
		SQL: `SELECT id FROM machine`})
	if reasonOf2(err) != ReasonForbidden {
		t.Errorf("a caller whose rows are cut where the model has no scope key: %v %v", r, err)
	}
}

// [REQ-165] The condition of the scope uses the index of the scope key when every rule cuts by it, and a caller who reads every row uses none of it.
func TestTheScopeKeyIsReadFromItsIndex(t *testing.T) {
	w := scWorld(t)
	w.run(fmt.Sprintf(`INSERT INTO %[1]s (obj_no, ref, type_no, name, min_grade, seq_from) SELECT n, 'r'||n, 1, 'o'||n, 0, 1 FROM generate_series(1000, 30000) n`, w.tbl(1, pgschema.TableObject)))
	w.run(fmt.Sprintf(`INSERT INTO %[1]s (obj_no, ref, name, min_grade, doc, content_hash, row_hash, seq_from)
		SELECT n, 'r'||n, 'o'||n, 0, jsonb_build_object('%[2]d', jsonb_build_object('v', 'team-' || (n %% 500))), '\x00', '\x00', 1 FROM generate_series(1000, 30000) n`,
		w.tbl(1, pgschema.TypeTable(1)), scTeam))
	w.run(`ANALYZE`)
	scope := scRules(t, w, teamRule("team-7"))
	plan := w.explainAnalyze(t, scope, `SELECT id FROM machine`)
	if !strings.Contains(plan, "Index") || !strings.Contains(plan, "never executed") {
		t.Errorf("the rows of the team were not asked of the index of the key, or the other ways were run:\n%s", plan)
	}
	if strings.Contains(plan, "Seq Scan on t_1 ") && !strings.Contains(plan, "never executed") {
		t.Errorf("the table of the machines was read in full:\n%s", plan)
	}
	// a rule that does not cut by the key gets the rows by the condition of each row, and the answer is still right
	zone := scRules(t, w, teamRule("team-7"), model.ScopeRule{Conditions: map[string][]string{"org.zone": {"z2"}}})
	r, err := w.scAsk(zone, `SELECT count(*)::text FROM machine`)
	if err != nil {
		t.Fatal(err)
	}
	if n := fmt.Sprint(r.Rows[0][0]); n == "0" {
		t.Errorf("a rule that cuts by another key gave no row: %s", n)
	}
}

// rawScoped runs a statement as a caller whose rows are cut with no screen: what the database alone does with it.
func (w *world) rawScoped(scope *model.RowScope, grade model.Sensitivity, q string, args ...any) (*Result, error) {
	req := Request{Caller: person("mallory"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: grade, Scope: scope, SQL: q, Args: args}
	release, err := w.exec.admit(poolOf(req.Path), req)
	if err != nil {
		return nil, err
	}
	defer release()
	return w.exec.execute(context.Background(), req, &Screened{Text: strings.TrimSpace(q)}, poolOf(req.Path), w.exec.planOf(req))
}

// explainAnalyze is the plan of a statement as the scoped role runs it, with the counts of what ran, made as the superuser of the test server (the executor gives no plan to
// a caller whose rows are cut).
func (w *world) explainAnalyze(t *testing.T, scope *model.RowScope, q string) string {
	t.Helper()
	ctx := context.Background()
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, st := range []string{
		`SELECT set_config('` + pgschema.RowScopeSetting + `', '` + strings.ReplaceAll(scope.Setting(), "'", "''") + `', true)`,
		`SET LOCAL ROLE ` + pgschema.QuoteIdent(pgschema.QueryRoleName(w.token, 1, model.SensitivityOpen)),
		`SET LOCAL search_path = ` + pgschema.ScopedSearchPath(1, model.SensitivityOpen, false),
	} {
		if _, err := tx.ExecContext(ctx, st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
	rows, err := tx.QueryContext(ctx, `EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF) `+q)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}
