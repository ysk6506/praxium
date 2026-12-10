package queryexec

import (
	"context"
	"database/sql"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The functions whose right to run is taken back from everyone (query-execution.md 2.2). A role of a grade is not given them by name, so
// this is the part of the defence that makes the query "pg_sleep(100)" or "lo_import('/etc/passwd')" a refusal of the database and
// not only of the screen. The list is made of exact names and of the families by their prefix; the statements are made from what the catalog
// of the server has, so a function that a later version adds to a family is taken in too.
var (
	dangerousNames = []string{
		"set_config", "pg_notify", "pg_logical_emit_message", "pg_export_snapshot", "pg_reload_conf", "pg_log_backend_memory_contexts",
		"pg_terminate_backend", "pg_cancel_backend", "pg_stat_file", "pg_rotate_logfile", "pg_switch_wal", "pg_create_restore_point",
		"pg_promote", "ts_stat",
	}
	dangerousPrefixes = []string{
		"lo_", "pg_advisory_", "pg_try_advisory_", "pg_sleep", "pg_read_", "pg_ls_", "pg_current_xact_id", "txid_current", "pg_replication_", "pg_backup_",
		"pg_wal_", "query_to_xml", "cursor_to_xml", "table_to_xml", "schema_to_xml", "database_to_xml", "pg_stat_get_activity",
		"pg_copy_", "pg_create_", "pg_drop_",
	}
	// dangerousExtensions are extensions that put a way out of the database (files, other servers, other languages) in it.
	dangerousExtensions = []string{"dblink", "postgres_fdw", "file_fdw", "adminpack", "plpython3u", "plpythonu", "plperlu", "pltclu", "lo"}
)

// matchSQL is the condition on pg_proc (alias p) of the functions in the lists, with the two lists as the arguments $1 and $2.
const matchSQL = `p.pronamespace = 'pg_catalog'::regnamespace AND (p.proname = ANY (string_to_array($1, ',')) OR p.proname LIKE ANY (string_to_array($2, ',')))`

func likes() []string {
	out := make([]string, len(dangerousPrefixes))
	for i, p := range dangerousPrefixes {
		out[i] = strings.ReplaceAll(p, "_", `\_`) + "%"
	}
	return out
}

// Harden takes back, from the public, the right to run the dangerous functions, to read the view of the sessions, and to use the language of
// DO, and gives them to the account that runs it, which is the account of the executor and of the schema manager. It needs a role that owns the
// functions of the catalog (a superuser); with a role that does not, PostgreSQL leaves the rights as they were, and CheckHardened says so. It
// can be run again.
func Harden(ctx context.Context, h *pgconn.Handle) error { return HardenFor(ctx, h, "") }

// HardenFor does what Harden does and gives the rights to the role grantee, the account the server logs in as, so that a superuser can harden
// the database once and the server run as an account that is not one (ADR-0214). An empty grantee is the account that runs it. The role has to exist.
func HardenFor(ctx context.Context, h *pgconn.Handle, grantee string) error {
	tx, err := h.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, HardenScript(grantee)); err != nil {
		return err
	}
	return tx.Commit()
}

// HardenScript is the hardening as one SQL statement (a DO block) that a superuser can run with psql where the program cannot reach the database: the
// functions are found in the catalog of the server that runs it, so a function that a later version adds to a family is taken in too. HardenFor runs
// the same text, so there is one list of what is taken back.
func HardenScript(grantee string) string {
	to := "' TO CURRENT_USER'"
	if grantee != "" {
		to = "' TO ' || quote_ident(" + sqlLiteral(grantee) + ")"
	}
	where := strings.NewReplacer("$1", sqlLiteral(strings.Join(dangerousNames, ",")), "$2", sqlLiteral(strings.Join(likes(), ","))).Replace(matchSQL)
	return `DO $harden$
DECLARE r record;
BEGIN
  FOR r IN SELECT format('%I.%I(%s)', 'pg_catalog', p.proname, pg_get_function_identity_arguments(p.oid)) AS sig
      FROM pg_catalog.pg_proc p WHERE ` + where + ` ORDER BY 1 LOOP
    EXECUTE 'REVOKE EXECUTE ON FUNCTION ' || r.sig || ' FROM PUBLIC';
    EXECUTE 'GRANT EXECUTE ON FUNCTION ' || r.sig || ` + to + `;
  END LOOP;
  EXECUTE 'REVOKE USAGE ON LANGUAGE plpgsql FROM PUBLIC';
  EXECUTE 'GRANT USAGE ON LANGUAGE plpgsql' || ` + to + `;
  EXECUTE 'REVOKE SELECT ON pg_catalog.pg_stat_activity FROM PUBLIC';
  EXECUTE 'GRANT SELECT ON pg_catalog.pg_stat_activity' || ` + to + `;
END
$harden$;`
}

// sqlLiteral is a text as an SQL string literal.
func sqlLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// CheckHardened says whether the database is as Harden leaves it. It asks the server and does not read statements: whether the public may run
// each function, use the language, read the view, and which dangerous extensions are installed. The error names what is wrong, not more than a
// few names.
func CheckHardened(ctx context.Context, h *pgconn.Handle) error {
	var open, ext sql.NullString
	var lang, view bool
	err := h.QueryRowContext(ctx, `SELECT
		(SELECT string_agg(p.proname || '(' || pg_get_function_identity_arguments(p.oid) || ')', ', ' ORDER BY p.proname)
		   FROM (SELECT * FROM pg_catalog.pg_proc p WHERE `+matchSQL+` AND has_function_privilege('public', p.oid, 'EXECUTE') LIMIT 5) p),
		has_language_privilege('public', 'plpgsql', 'USAGE'),
		has_table_privilege('public', 'pg_catalog.pg_stat_activity', 'SELECT'),
		(SELECT string_agg(extname, ', ') FROM pg_catalog.pg_extension WHERE extname = ANY (string_to_array($3, ',')))`,
		strings.Join(dangerousNames, ","), strings.Join(likes(), ","), strings.Join(dangerousExtensions, ",")).Scan(&open, &lang, &view, &ext)
	if err != nil {
		return newError(ReasonInternal, err)
	}
	var problems []string
	if open.Valid {
		problems = append(problems, "the public may run "+open.String)
	}
	if lang {
		problems = append(problems, "the public may use the language plpgsql (DO)")
	}
	if view {
		problems = append(problems, "the public may read pg_stat_activity")
	}
	if ext.Valid {
		problems = append(problems, "the extension "+ext.String+" is installed")
	}
	if len(problems) == 0 {
		return nil
	}
	x := newError(ReasonUnhardened, nil)
	x.Value = strings.Join(problems, "; ")
	return x
}
