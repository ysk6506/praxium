package main

import (
	"flag"
	"io"

	"github.com/ysk6506/praxium/backend/internal/devauth"
)

// newServeFlags is the flag set of api serve (the options are in api.go).
func newServeFlags(o *serveOptions) *flag.FlagSet {
	fs := flag.NewFlagSet("api serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.addr, "addr", "127.0.0.1:8080", "where to listen, host:port")
	fs.StringVar(&o.mode, "mode", devauth.ModeProduction, "development or production (built-in authentication; needs -store file or postgres)")
	fs.StringVar(&o.tokenFile, "dev-token-file", "", "development mode: the file that holds the access token (at least 16 characters; environment PRAXIUM_DEV_TOKEN works too)")
	fs.StringVar(&o.subject, "dev-subject", "dev-user", "development mode: the subject a caller with the token is")
	fs.StringVar(&o.roles, "dev-roles", "viewer", "development mode: the roles of that subject, comma separated")
	fs.StringVar(&o.truth, "dev-truth", "", "development mode: a truth file of praxium worldgen to load into the KG before serving")
	fs.StringVar(&o.store, "store", storeMemory, "memory, postgres or file")
	fs.StringVar(&o.storeDSNFile, "store-dsn-file", "", "-store postgres: the file that holds the connection string")
	addPoolFlags(fs, o)
	fs.IntVar(&o.dbMaxConns, "db-max-connections", 0, "-store postgres: the most connections the server holds to PostgreSQL, all its parts and the lock of the server together (default 40); "+
		"the parts share it, and a start that cannot fit them is refused")
	fs.BoolVar(&o.web, "web", true, "serve the web UI at / (false: the API only)")
	fs.StringVar(&o.storeDataDir, "store-data-dir", "", "-store file: the data folder that keeps the KG (and, in production, the users and tokens); "+
		"-store postgres: the data folder of the definitions and secrets; the server marks it as served (the file SERVING), so no command writes it behind the server")
	fs.StringVar(&o.tlsCert, "tls-cert", "", "the PEM file of the TLS certificate; with -tls-key the server speaks HTTPS")
	fs.StringVar(&o.tlsKey, "tls-key", "", "the PEM file of the TLS private key")
	fs.BoolVar(&o.behindProxy, "behind-proxy", false, "a reverse proxy in front ends TLS and sets X-Forwarded-For; allows plain HTTP on a non-loopback address")
	addMCPFlags(fs, &o.mcp, false)
	addOIDCFlags(fs, &o.oidc)
	addBrowserFlags(fs, &o.browser)
	addEventFlags(fs, &o.events)
	addSourceFlags(fs, &o.sources)
	serverSoloFlag(fs, &o.soloApproval)
	fs.IntVar(&o.totalCap, "total-cap", 0, "how many matches a list counts exactly: a list with more says this number and total_relation gte (the setting total_cap; default 10000)")
	fs.BoolVar(&o.autoMerge, "auto-merge", false, "the server merges the approved proposals of the merge queue itself, in the order of the queue, each one that is ready (its approvals met, its migration written); "+
		"the first run of what a change of a high risk grade reaches still waits for its review")
	addFalkorFlags(fs, &o.falkor)
	addQueryFlags(fs, &o.queries)
	addAuditFlags(fs, &o.audit)
	addHistoryFlags(fs, &o.history)
	fs.DurationVar(&o.definitionsPoll, "definitions-poll", defaultDefinitionsPoll, "-store postgres with -store-data-dir: how often the server looks whether the head "+
		"of the definitions changed and follows it without a restart (0: only when POST /v1/definitions:reload asks)")
	fs.BoolVar(&o.allowUnverifiedDBTLS, "allow-unverified-db-tls", false, "production mode: allow a PostgreSQL connection to another machine that does not check the server certificate (the start log warns)")
	return fs
}
