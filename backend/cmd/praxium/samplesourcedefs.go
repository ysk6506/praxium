package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The SQL and the definitions of the sample source (REQ-419, ADR-0200).

// ---- the SQL

var sqlName = func(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for i, c := range []byte(s) {
		if !(c == '_' || c >= 'a' && c <= 'z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func sqlText(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func sampleSQLOut(f *sampleFlags, fs *flag.FlagSet, stdout io.Writer) error {
	if err := f.check(fs, 0); err != nil {
		return err
	}
	if !sqlName(f.schema) || !sqlName(f.role) {
		return kernel.Errorf(kernel.CodeInvalidValue, "-schema and -role are lower-case letters, digits and _, and begin with a letter or _")
	}
	world, err := sampleWorldOf(f.seed, f.scale)
	if err != nil {
		return err
	}
	_, err = io.WriteString(stdout, sampleSQL(world, f.schema, f.role))
	return err
}

// sampleSQL is the script that makes the tables of the sample world and a role that can only read them. The role has no password here: the
// person who runs the script sets one from a secret of their own, so no value of one is in the script.
func sampleSQL(w sampleWorld, schema, role string) string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "-- The sample source of praxium (invented data), for a PostgreSQL database that is only for trying.\n")
	fmt.Fprintf(&b, "-- Run it as a role that may create schemas and roles. The role %s can only read it; set its password yourself:\n", role)
	fmt.Fprintf(&b, "--   ALTER ROLE %s PASSWORD '<a password from your own secret>';\n", role)
	b.WriteString("SET standard_conforming_strings = on;\nBEGIN;\n")
	fmt.Fprintf(&b, "CREATE SCHEMA %s;\n", schema)
	fmt.Fprintf(&b, "CREATE TABLE %s.racks (rack_id text PRIMARY KEY, name text NOT NULL, asset_tag text, total_u integer);\n", schema)
	fmt.Fprintf(&b, "CREATE TABLE %s.servers (asset_id text PRIMARY KEY, name text NOT NULL, manufacturer text, serial_number text, rack_id text REFERENCES %s.racks (rack_id), power_state text);\n", schema, schema)
	for i := 0; i < len(w.Racks); i += 100 {
		fmt.Fprintf(&b, "INSERT INTO %s.racks (rack_id, name, asset_tag, total_u) VALUES\n", schema)
		for j, r := range w.Racks[i:min(i+100, len(w.Racks))] {
			fmt.Fprintf(&b, "%s(%s, %s, %s, %d)", sep(j), sqlText(r.ID), sqlText(r.Name), sqlText(r.AssetTag), r.TotalU)
		}
		b.WriteString(";\n")
	}
	for i := 0; i < len(w.Servers); i += 100 {
		fmt.Fprintf(&b, "INSERT INTO %s.servers (asset_id, name, manufacturer, serial_number, rack_id, power_state) VALUES\n", schema)
		for j, s := range w.Servers[i:min(i+100, len(w.Servers))] {
			fmt.Fprintf(&b, "%s(%s, %s, %s, %s, %s, %s)", sep(j), sqlText(s.ID), sqlText(s.Name), sqlText(s.Manufacturer), sqlText(s.Serial), sqlText(s.RackID), sqlText(s.PowerState))
		}
		b.WriteString(";\n")
	}
	fmt.Fprintf(&b, "CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;\n", role)
	fmt.Fprintf(&b, "ALTER ROLE %s SET default_transaction_read_only = on;\n", role)
	fmt.Fprintf(&b, "REVOKE ALL ON SCHEMA %s FROM PUBLIC;\n", schema)
	fmt.Fprintf(&b, "GRANT USAGE ON SCHEMA %s TO %s;\n", schema, role)
	fmt.Fprintf(&b, "GRANT SELECT ON %s.racks, %s.servers TO %s;\n", schema, schema, role)
	b.WriteString("COMMIT;\n")
	return b.String()
}

func sep(i int) string {
	if i == 0 {
		return ""
	}
	return ",\n"
}

// ---- the definitions

func sampleDefinitionsOut(f *sampleFlags, fs *flag.FlagSet, stdout io.Writer) error {
	if err := f.check(fs, 0); err != nil {
		return err
	}
	var text string
	switch which := f.kind; which {
	case "http-source":
		text = sampleHTTPSource(f.baseURL, f.secretID)
	case "postgres-source":
		if !sqlName(f.schema) {
			return kernel.Errorf(kernel.CodeInvalidValue, "-schema is lower-case letters, digits and _, and begins with a letter or _")
		}
		text = samplePostgresSource(f.host, f.port, f.database, f.schema, f.secretID)
	case "mapping":
		text = sampleMapping
	default:
		return kernel.Errorf(kernel.CodeInvalidValue, "definitions gives http-source, postgres-source or mapping, not %q", which)
	}
	_, err := io.WriteString(stdout, text)
	return err
}

const sampleRackColumns = `[{"name":"rack_id"},{"name":"name"},{"name":"asset_tag"},{"name":"total_u"}]`
const sampleServerColumns = `[{"name":"asset_id"},{"name":"name"},{"name":"manufacturer"},{"name":"serial_number"},{"name":"rack_id"},{"name":"power_state"}]`

// sampleHTTPSource is the source that reads the API: a token by client credentials, the racks by page number with the total, the servers by the
// address of the next page.
func sampleHTTPSource(baseURL, secret string) string {
	return fmt.Sprintf(`{"version":1,"id":"src_sample_api","name":"Sample API","adapter":"http",
 "connection":{"base_url":%q,
  "auth":{"kind":"token_request","credential":{"secret_id":%q},
   "request":{"path":"/oauth2/token","format":"form","body":{"grant_type":"client_credentials","client_id":"{{credential.username}}","client_secret":"{{credential.password}}"}},
   "token_path":"access_token","expires_in_path":"expires_in"}},
 "datasets":[
  {"id":"ds_racks","request":{"path":"/racks"},"records_path":"items",
   "pagination":{"kind":"page","page_param":"page","size_param":"page_size","size":50,"first_page":1,"total_path":"total"},
   "natural_key":["rack_id"],"columns":%s},
  {"id":"ds_servers","request":{"path":"/servers"},"records_path":"items",
   "pagination":{"kind":"next_url","next_path":"next","size_param":"page_size","size":50},
   "natural_key":["asset_id"],"columns":%s}]}
`, baseURL, secret, sampleRackColumns, sampleServerColumns)
}

// samplePostgresSource is the source that reads the tables the SQL makes, as the role that can only read.
func samplePostgresSource(host string, port int, database, schema, secret string) string {
	return fmt.Sprintf(`{"version":1,"id":"src_sample_db","name":"Sample database","adapter":"postgres",
 "connection":{"host":%q,"port":%d,"database":%q,"credential":{"secret_id":%q},"sslmode":%q},
 "datasets":[
  {"id":"ds_racks","table":%q,"natural_key":["rack_id"],"columns":%s},
  {"id":"ds_servers","table":%q,"natural_key":["asset_id"],"columns":%s}]}
`, host, port, database, secret, sslFor(host), schema+".racks", sampleRackColumns, schema+".servers", sampleServerColumns)
}

// sslFor is the TLS mode of the source: the sample database on this computer has no TLS, any other host is reached with it verified.
func sslFor(host string) string {
	if ip := net.ParseIP(host); host == "localhost" || ip != nil && ip.IsLoopback() {
		return "disable"
	}
	return "verify-full"
}

// sampleMapping reads the datasets that either source has (the same ids and columns): racks and servers, and the servers mounted in their racks.
const sampleMapping = `{"id":"map_sample","feeds":[
 {"id":"f_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"name"},{"attribute":"asset_tag","column":"asset_tag"}],
  "identity":[{"components":[{"property":"asset_tag","column":"asset_tag"}],"priority":1}]},
 {"id":"f_server","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"name"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial_number"}],"priority":1}]}],
"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["rack_id"]},"to":{"feed":"f_rack","columns":["rack_id"]},"condition":"same_key","basis":"declared"}]}
`
