package main

import "flag"

const apiServeUsage = "usage: praxium api serve [-addr host:port] [-mode production|development] [-store file|postgres|memory] [-tls-cert F -tls-key F | -behind-proxy] [-mcp[=false]] [-mcp-allowed-origins list] [-api-allowed-origins list] [-oidc-issuer url -oidc-audience name -oidc-rules-file F] [flags]"

const apiServeBody = `Runs the REST API server (docs/design-docs/rest-api.md) and, unless -web=false, the web UI at / (ADR-0035).

Production mode (the default) signs callers in with access tokens that "praxium admin" makes (ADR-0044); there are no
passwords. It needs a store that survives a restart and an administrator, so the first time:
  1. praxium admin bootstrap -name root -store file -store-data-dir /var/lib/praxium    (prints the first token, once)
  2. praxium api serve -store file -store-data-dir /var/lib/praxium
The users and tokens are kept beside the KG: in the data folder (-store file) or the database (-store postgres). Production
refuses the memory store, the development token flags and PRAXIUM_DEV_TOKEN. Access tokens must not cross a network in
plain text: on an address that is not loopback it needs -tls-cert and -tls-key, or -behind-proxy when a reverse proxy in
front ends TLS (then it believes the last address in X-Forwarded-For as the caller's).

With -store postgres, production also checks the link to the database (ADR-0064): when the host in the connection string
is on another machine, sslmode must be verify-full or verify-ca, so the server certificate is checked (add sslrootcert=FILE
if the certificate is not from a CA this machine trusts). A database on this machine (127.0.0.1, ::1, localhost, a Unix
socket) needs nothing. If the link is protected in another way, -allow-unverified-db-tls lets the server start and
writes a warning to the start log. A connection string that does not say sslmode counts as require, which does not check.

To look around without any of this use "praxium local" (your own KG, built with praxium ingest run). For development use -mode development: it takes one access token from -dev-token-file (a file
with the token; the environment variable PRAXIUM_DEV_TOKEN also works, the file wins) and treats a caller with it as the
subject -dev-subject with the roles -dev-roles.

The read-only MCP interface (POST /mcp, ADR-0062) is off in production until you start with -mcp, and on in development
mode. It takes only the token of a service account that holds the viewer role and no other (in development mode the token
of the run). -mcp-allowed-origins lists the browser origins that may call it (none by default).

People sign in to a web page with your OpenID Connect provider (ADR-0221): give -oidc-issuer, -oidc-audience and -oidc-rules-file
and the server also takes the access tokens of that provider as "Authorization: Bearer". It checks the signature (RS256 and ES256
with the keys of the discovery document of the issuer), the issuer, the audience and the times, and the rules of the file turn
the groups of the token into roles and grants. The server keeps no session and sets no cookie. The tokens of the service accounts
work as before. A web page of another origin needs that origin in -api-allowed-origins (a browser blocks it otherwise; without it
there is no CORS). docs/guides/operate-the-server.md has the whole set-up, and the way to put the page and the API on one origin instead.

-store file keeps the KG in a data folder (-store-data-dir, ADR-0034); -store postgres reads the connection string
from a file (-store-dsn-file) so no secret is in the process list. The connections are three pools: writes (always the
primary server; -store-write-conns, 8), reads (-store-read-conns, 8, with -store-read-dsn-file for another connection
string) and free-form queries (-store-query-conns, 4) in every part of the server (the KGs, the runs of the sources, the graph stores, the observability,
the queries); the server holds at most -db-max-connections (40) to PostgreSQL in all, the lock of the server included, divides them among the parts it runs and
refuses to start when they do not fit; -store-new-conns-per-second (20) spaces new connections. A connection whose peer vanished is noticed in
about 30 seconds: -store-tcp-keepalive-idle (10s), -store-tcp-keepalive-interval (5s), -store-tcp-keepalive-count (3) and -store-tcp-user-timeout (30s,
Linux only) set the TCP keepalive and TCP_USER_TIMEOUT of every connection; a negative value turns one off. The
server refuses to start on PostgreSQL older than 18, and while an environment variable of the driver (PGHOST, ...) is set.

With -store postgres, -store-data-dir is the folder of the definitions and secrets (ADR-0133): the server reads the
organization properties in it when it starts and does not make it. The server marks the folder as served (the file SERVING, a lock of the
system that goes when the server ends, however it ends), so praxium ingest import, praxium model apply and praxium definitions revert
refuse to write it while the server runs and say to name the server instead (-endpoint, no -data-dir): the change then goes there as a
proposal that is graded and approved (ADR-0252). Writing the folder is for the first install and for a machine with no server running.
praxium secret put does write it while the server runs (the next run sees the secret).
-source-ingestion (off by default) lets the server drive the runs of the sources defined there: the REST routes start, read,
cancel, confirm and discard the runs (POST /v1/sync-runs, /v1/sync-runs/{id}:confirm, :discard), a source may run on a schedule, and
the sources, their definitions and the secrets are written through REST as well (POST /v1/secrets, the routes of the definitions
make proposals that are approved before they are merged). It needs -store postgres, -store-data-dir and -secrets-key-file (the
master key, outside the folder).
Each run makes the server follow the definitions first and reads by the set it then holds, and the secrets as they are;
at most four runs go at once, and the others wait.
The server holds its runs under -instance-name (default: the host name and the port; in Kubernetes give the pod's name): when it
stops, its runs are left where they are, and a server of the same name takes them over at once when it starts, another one
once their lease (60 seconds) has run out. No source may reach the server's own address or its own PostgreSQL; a source may be reached
without TLS on the loopback only, unless -source-plaintext-ranges names its addresses, and -source-deny-ranges refuses
more addresses. A file source is read by the server from its input folder (-source-inbox, a file name in the definition and no path);
a server started without one reads no file source, and praxium ingest run reads it.

example:
  praxium admin bootstrap -name root -store file -store-data-dir /var/lib/praxium
  praxium api serve -addr 127.0.0.1:8080 -store file -store-data-dir /var/lib/praxium
  praxium worldgen -scale 500 -seed 7 -out /tmp/world
  printf 'dev-token-not-a-secret' > /tmp/dev.tok
  praxium api serve -mode development -dev-token-file /tmp/dev.tok -dev-truth /tmp/world/truth.jsonl
`

// apiHelpEntries are the help entries of this file's commands.
func apiHelpEntries(out map[string]helpEntry) {
	out["api serve"] = helpEntry{usage: apiServeUsage, body: apiServeBody, flags: func() *flag.FlagSet { return newServeFlags(&serveOptions{}) }}
}
