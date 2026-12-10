package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The PostgreSQL of deploy/kubernetes/with-postgres (ADR-0136): TLS, the one role that may come in from the network, and
// the rights that role has.

// kmfPGSettings reads the "-c name=value" pairs of the arguments of the postgres container.
func kmfPGSettings(args []string) map[string]string {
	out := map[string]string{}
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "-c" {
			continue
		}
		name, value, _ := strings.Cut(args[i+1], "=")
		out[name] = value
	}
	return out
}

// kmfReadFile reads a file of deploy/kubernetes/with-postgres.
func kmfReadFile(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(kmfRoot(t), "with-postgres", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// kmfCode is the text of a file without its comment lines.
func kmfCode(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "--") {
			out = append(out, l)
		}
	}
	return out
}

// TestKmfPostgresOverlay: the database of with-postgres is PostgreSQL 18 with TLS on, lets in from the network only the role
// of the server, to its database, over TLS with a password, and that role can make roles (the server makes one per
// sensitivity level of a KG, ADR-0113) without being a superuser. The server's own rule needs the certificate: its database
// check refuses a link that does not verify the other end (ADR-0064).
//
// [REQ-733] [REQ-133]
func TestKmfPostgresOverlay(t *testing.T) {
	pod, c := kmfFind(t, "with-postgres/postgres.yaml", "postgres")
	if got := c.kmfStr("image"); got != kmfRegistry+"postgres:18" {
		t.Errorf("the image is %q, want %spostgres:18", got, kmfRegistry)
	}
	set := kmfPGSettings(c.kmfStrs("args"))
	if set["ssl"] != "on" || set["max_locks_per_transaction"] != "128" {
		t.Errorf("ssl must be on and max_locks_per_transaction 128 (ADR-0095): %v", set)
	}
	for _, name := range []string{"ssl_cert_file", "ssl_key_file", "hba_file"} {
		if kmfMountOf(c, set[name]) == nil {
			t.Errorf("%s=%q is inside no mountPath of the container", name, set[name])
		}
	}
	if m := kmfMountOf(c, set["ssl_key_file"]); m != nil && kmfVolume(pod, m.kmfStr("name")).kmfStr("secret", "secretName") == "" {
		t.Error("the key of PostgreSQL is not in a secret volume")
	}
	kmfCheckHBA(t, kmfCode(kmfReadFile(t, "pg_hba.conf")))
	kmfCheckRoleScript(t, strings.Join(kmfCode(kmfReadFile(t, "init/10-praxium-role.sh")), "\n"))
}

var kmfGuideDSN = regexp.MustCompile(`printf '(host=[^']*)'`)

// TestKmfGuideDSNPassesTheTLSRule: the connection string the guide tells the installer to write is one the server accepts in
// production mode for a database in another pod, and the same string with the TLS check turned off is refused, so the
// check can tell them apart.
//
// [REQ-733]
func TestKmfGuideDSNPassesTheTLSRule(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "guides", "install-on-kubernetes.md"))
	if err != nil {
		t.Fatal(err)
	}
	m := kmfGuideDSN.FindStringSubmatch(string(guide))
	if m == nil {
		t.Fatal("the guide has no printf 'host=...' line that writes the DSN")
	}
	dsn := strings.Replace(m[1], "%s", "example-password", 1)
	o := serveOptions{mode: "production", store: storePostgres, storeDSNFile: "/etc/praxium/db/dsn"}
	for _, c := range []struct {
		name, dsn string
		refused   bool
	}{{"as written", dsn, false}, {"with sslmode=disable", strings.Replace(dsn, "sslmode=verify-full", "sslmode=disable", 1), true}} {
		d, _, cancel := apiDeps(map[string]string{o.storeDSNFile: c.dsn}, nil)
		err := checkDBTLS(o, d)
		cancel()
		if (err != nil) != c.refused {
			t.Errorf("%s: checkDBTLS gave %v, refused should be %v (%s)", c.name, err, c.refused, c.dsn)
		}
	}
}

// kmfCheckHBA: the rules are the socket of the container and one line for the role of the server over TLS.
func kmfCheckHBA(t *testing.T, rules []string) {
	t.Helper()
	var network []string
	for _, r := range rules {
		f := strings.Fields(r)
		switch {
		case f[0] == "local":
		case f[0] == "hostssl":
			network = append(network, r)
		default:
			t.Errorf("pg_hba.conf has the rule %q: only local and hostssl are there", r)
		}
		if f[len(f)-1] != "scram-sha-256" && f[0] != "local" {
			t.Errorf("pg_hba.conf: %q does not ask for scram-sha-256", r)
		}
	}
	if len(network) != 1 || len(strings.Fields(network[0])) != 5 || strings.Fields(network[0])[1] != "praxium" || strings.Fields(network[0])[2] != "praxium" {
		t.Errorf("the network rules must be one hostssl line for the database and the role praxium: %v", network)
	}
}

var kmfGranted = regexp.MustCompile(`\b(SUPERUSER|CREATEDB|REPLICATION|BYPASSRLS)\b`)

// kmfCheckRoleScript: the script makes the role with CREATEROLE and no superuser, owner of its database, with the password
// read from the environment (never written in the file).
func kmfCheckRoleScript(t *testing.T, script string) {
	t.Helper()
	for _, want := range []string{"CREATE ROLE praxium LOGIN CREATEROLE NOSUPERUSER", "CREATE DATABASE praxium OWNER praxium", "\\getenv app_password PRAXIUM_DB_PASSWORD", "PASSWORD :'app_password'"} {
		if !strings.Contains(script, want) {
			t.Errorf("the role script lacks %q", want)
		}
	}
	// NOSUPERUSER is one word: a word that is SUPERUSER, CREATEDB or REPLICATION by itself is a right that is given.
	if given := kmfGranted.FindAllString(script, -1); len(given) != 0 {
		t.Errorf("the role script gives rights the server does not need: %v", given)
	}
}
