package cli

import "strings"

// The help of the client commands. Each entry is what `praxium <command> --help` prints: a usage line, what the command
// does, its flags with their defaults, and examples. The usage line is also what a wrong command line prints, with a
// pointer to the help, so a mistake never prints the whole list.

const globalFlagsHelp = `global flags (before or after the command):
  --endpoint URL   the server to ask (default http://127.0.0.1:8080; environment PRAXIUM_ENDPOINT)
  --token TOKEN    the access token (environment PRAXIUM_TOKEN). praxium local prints its own
  --config FILE    a JSON file {"endpoint": "...", "token": "..."} (environment PRAXIUM_CONFIG)
  --json           print JSON instead of a table
  A flag wins over its environment variable, which wins over the config file.
`

const readFlagsHelp = `read flags (the point of the KG to read, and how much):
  --kg NAME         the KG to read (default main)
  --at-seq N        read the state as of change number N
  --version ID      read an older KG version
  --view VIEW       as_observed (default) or as_designed
  --min-seq N       wait until change number N is readable (with --wait)
  --wait DURATION   how long to wait for --min-seq, such as PT5S
  --limit N         rows per page
  --all             follow every page (default: one page)
  --summary         counts only, no rows
`

type helpEntry struct {
	usage string
	body  string
}

var helpEntries = map[string]helpEntry{
	"whoami": {
		usage: "usage: praxium whoami",
		body: `Says who the access token is: the user or service account, its roles, and the token's state and expiry.
Use it to check a token you were given.

example:
  praxium whoami
`},
	"admin": {
		usage: "usage: praxium admin bootstrap|issue-token|user|account|token|webhook-key ...",
		body: `Manages who may call the server. Every answer says who; passwords do not exist, access tokens do.
  bootstrap     (at the server, offline) make the first administrator and print its token once
  issue-token   (at the server, offline) print a new token for an existing user, to get back in
  user          list, create and disable users (people)
  account       list, create and disable service accounts (programs, such as an ingester)
  token         list, create and revoke access tokens
  webhook-key   list, issue, rotate, retire and revoke the keys of the receiving webhooks of a source
The last four call the server and need the token of an administrator (webhook-key: of an operator or an administrator).
Run "praxium admin bootstrap --help", "praxium admin user --help" and so on.
`},
	"admin user": {
		usage: "usage: praxium admin user list|show|create|set-roles|disable|enable ...",
		body: `Users: people who sign in with an access token.
  list                                 list users (--state active|disabled, --limit, --all)
  show NAME                            one user with its roles and tag
  create NAME --role R [--role R] [--display-name X] [--description X]
  set-roles NAME --role R [--role R] --reason TEXT   the roles the user holds from now on, exactly these (kept in the audit record)
  disable NAME                         refuse every token of the user from now on
  enable NAME                          turn a disabled user on again; every token it held before is ended, make new ones

A name is lower-case letters, digits and . _ @ - (at most 64). A user cannot hold the ingester role.

example:
  praxium admin user create ada --role viewer --display-name "Ada Example"
`},
	"admin account": {
		usage: "usage: praxium admin account list|create|disable|rotate-token ...",
		body: `Service accounts: programs that call the server, such as an ingester.
  list                                 list service accounts (--state, --limit, --all)
  create NAME --role R [--role R] [--description X]
  disable NAME                         refuse every token of the account from now on
  rotate-token NAME --token-id ID [--grace-seconds N] [--expires-in-days N] [--description X]
                                       make a new token for the account, shown once; the old one (an id from "admin token list")
                                       works for the grace period (default 86400, at most 604800, 0 ends it at once)

A service account cannot hold the admin role.

example:
  praxium admin account create ingest-demo --role ingester
`},
	"admin token": {
		usage: "usage: praxium admin token list|create|revoke ...",
		body: `Access tokens. A token is shown once, when it is made; the server keeps only a hash of its secret.
  list                                 list tokens (--owner NAME, --state active|expired|revoked, --limit, --all)
  create --owner NAME [--role R]... [--expires-in-days N] [--description X]
  revoke TOKEN-ID                      refuse the token from now on (the id is in "token list", not the token itself)

A token expires: in 90 days unless --expires-in-days (1 to 365) says otherwise. A
token carries the roles asked, which must be roles of its owner, or all of them. An administrator sees and revokes
any token; any other caller only its own.

example:
  praxium admin token create --owner ada --role viewer --expires-in-days 30 --description "dashboard"
`},
	"admin webhook-key": {
		usage: "usage: praxium admin webhook-key list|issue|rotate|retire|revoke SOURCE [WEBHOOK] ...",
		body: `The keys the products that call the receiving webhooks of a source prove themselves with. The webhooks are the ones the definition of the source declares.
  list SOURCE                          the webhooks of the source and whether each has a key (never a value)
  issue SOURCE WEBHOOK                 make the first key; the secret is shown once
  rotate SOURCE WEBHOOK                make a new version; the older ones stay good until retired; the secret is shown once
  retire SOURCE WEBHOOK --version N    retire one version
  revoke SOURCE WEBHOOK                delete the key with all its versions

The same keys are made by "praxium secret webhook-issue" at the server; both run the same code.

example:
  praxium admin webhook-key issue crm alerts
`},
	"health": {
		usage: "usage: praxium health",
		body: `Asks the server whether it is alive, ready and started. Exit code 0 when all three are fine.

example:
  praxium --endpoint http://127.0.0.1:8080 health
`},
	"types": {
		usage: "usage: praxium types list|get ...",
		body: `The types of the model: what kinds of objects and links a KG can hold.
  list   list types (--kind object|link|action|trait|scheme, --filter, --limit, --all)
  get    show one type by id or name
Run "praxium types list --help" or "praxium types get --help".
`},
	"types list": {
		usage: "usage: praxium types list [--kind K] [--filter field.op=value]... [--limit N] [--all]",
		body: `Lists the types of the model, one page by default.

flags:
  --kind K                    object (default), link, action, trait or scheme
  --filter field.op=value     keep what matches, such as layer.equals=service; may repeat
  --limit N                   rows per page
  --all                       follow every page

example:
  praxium types list --filter layer.equals=service --limit 10
`},
	"types get": {
		usage: "usage: praxium types get [--kind K] [--include a,b] <id-or-name>",
		body: `Shows one type by its id (such as ot.site) or its name (such as Rack).

flags:
  --kind K        object (default), link, action, trait or scheme
  --include a,b   add parts to the answer, such as effective_properties,ancestors

example:
  praxium types get Rack --include effective_properties
`},
	"catalog": {
		usage: "usage: praxium catalog [link-meanings|channels|error-codes|reason-codes|roles|value-types|layers]",
		body: `Shows a catalog of the API. Without a name it shows the list of catalogs.

example:
  praxium catalog layers
`},
	"kg": {
		usage: "usage: praxium kg list|get|definitions|raw-records ...",
		body: `The knowledge graphs of the server.
  list                 list KGs (--role, --state, --limit, --all)
  get                  show one KG (default main)
  definitions accept   take a KG back to the definitions of the server, after a program was taken back to a release before
  raw-records          read the raw records of a dataset of a source, with the values you may not read masked (--masks lists which columns are)
Run "praxium kg list --help", "praxium kg get --help" or "praxium kg definitions accept --help".
`},
	"kg definitions": {
		usage: "usage: praxium kg definitions accept [--kg main] [--dry-run]",
		body:  kgAcceptHelp},
	"kg definitions accept": {
		usage: "usage: praxium kg definitions accept [--kg main] [--dry-run]",
		body:  kgAcceptHelp},
	"kg raw-records": {
		usage: "usage: praxium kg raw-records SOURCE DATASET [--kg main] [--masks] [--limit N] [--all]",
		body: `Reads the records the KG keeps of a dataset of a source as they were received, before the mapping: the key, the fate (used, problem, filtered, unused),
whether the record was received with the current declaration of the dataset, and each value, or the reason it is masked in brackets. It needs the role
that inspects sources and a grant that reads the whole KG; every read is in the audit record.

flags:
  --kg KG      the KG (default main)
  --masks      list the columns instead, with whether you read their values and why not
  --limit N    records per page
  --all        follow every page

example:
  praxium kg raw-records crm servers --masks
`},
	"kg list": {
		usage: "usage: praxium kg list [--role R] [--state S] [--limit N] [--all]",
		body: `Lists the KGs of the server.

flags:
  --role R     keep KGs of this role, such as production
  --state S    keep KGs in this state, such as serving
  --limit N    rows per page
  --all        follow every page
`},
	"kg get": {
		usage: "usage: praxium kg get [KG]",
		body: `Shows one KG by name or id. Without a name it shows main, the production KG.

example:
  praxium kg get main
`},
	"object": {
		usage: "usage: praxium object get|links ...",
		body: `One object of a KG, by its id (the ids are in the output of "query find").
  get     show the object
  links   show its links and neighbors
Run "praxium object get --help" or "praxium object links --help".
`},
	"object get": {
		usage: "usage: praxium object get [--kg main] [--include a,b] [read flags] <object-id>",
		body: `Shows one object: its type, name, attributes and state.

flags:
  --include a,b   add parts to the answer

` + readFlagsHelp},
	"object links": {
		usage: "usage: praxium object links [--kg main] [--direction in|out|both] [--link-type T]... [--steps N] [read flags] <object-id>",
		body: `Shows the links of an object and the objects on their other end.

flags:
  --direction D    in, out or both (default both)
  --link-type T    only this link type; may repeat
  --steps N        walk this many links away (default 1)

` + readFlagsHelp},
	"query": {
		usage: "usage: praxium query find|get|neighbors ...",
		body: `Questions to a KG.
  find        find objects by type, trait, text, identifier or attribute
  get         get one object by id or identifier
  neighbors   walk the links around an object
Run "praxium query find --help" and so on.
`},
	"query find": {
		usage: "usage: praxium query find [--kg main] [--type T] [--no-subtypes] [--trait T] [--text X] [--identifier scheme:value] [--attr name.op=value]... [read flags]",
		body: `Finds objects. With no condition it lists the objects of the KG.

flags:
  --type T                   only objects of this type and its subtypes, such as PhysicalServer
  --no-subtypes              only this exact type
  --trait T                  only objects of types with this trait
  --text X                   objects whose name contains X
  --identifier scheme:value  the object that holds this identifier
  --attr name.op=value       a condition on an attribute (op: equals, in, prefix, range); may repeat.
                             in takes a comma list, range takes from..to. The operation is what follows the last
                             dot, so an organization property is written org.management_department.equals=Team1

example:
  praxium query find --type PhysicalServer --attr power_state.equals=on --limit 5
  praxium query find --type PhysicalServer --attr org.management_department.equals=Team1

` + readFlagsHelp},
	"query get": {
		usage: "usage: praxium query get [--kg main] [--include a,b] [read flags] <object-id> | --identifier scheme:value",
		body: `Gets one object by its id, or by an identifier it holds.

flags:
  --include a,b              add parts to the answer
  --identifier scheme:value  find the object by identifier instead of by id

` + readFlagsHelp},
	"query neighbors": {
		usage: "usage: praxium query neighbors [--kg main] [--direction D] [--link-type T]... [--meaning M]... [--peer-type T]... [--steps N] [read flags] <object-id>",
		body: `Walks the links around an object.

flags:
  --direction D   in, out or both
  --link-type T   only this link type; may repeat
  --meaning M     only links with this meaning; may repeat
  --peer-type T   only objects of this type on the other end; may repeat
  --steps N       walk this many links away

` + readFlagsHelp},
}

// kgAcceptHelp is the help of kg definitions accept (ADR-0164).
const kgAcceptHelp = `A program taken back to a release before reads the KGs a newer release wrote at once, and is refused its writes
(server_behind) until the KG is taken back to the definitions it holds. This does that, for operators: the server
takes the lease of the KG for a moment and writes one row of the record of its definitions; the storage of the KG is
not changed. It answers "nothing to do" when the server is not behind the KG.

flags:
  --kg K      the KG (default main)
  --dry-run   write nothing: say which attributes of the KG the server's model has not, and how many objects
              have a value of them now (the next run leaves those values out of the rows of now)

After it, the next run computes the whole KG again. A KG whose storage a newer generator made cannot be taken back:
restore the backup made before the upgrade.

example:
  praxium kg definitions accept --dry-run
  praxium kg definitions accept
`

// Help is the help text of a client command, found by its words ("kg", "kg list"), or false when there is none.
func Help(path []string) (string, bool) {
	entry, ok := helpEntries[strings.Join(path, " ")]
	if !ok {
		return "", false
	}
	return entry.usage + "\n\n" + entry.body + "\n" + globalFlagsHelp, true
}

// UsageLine is the one usage line of a client command, for the message of a wrong command line.
func UsageLine(path []string) string {
	for n := len(path); n > 0; n-- {
		if entry, ok := helpEntries[strings.Join(path[:n], " ")]; ok {
			return entry.usage
		}
	}
	return "usage: praxium <command> ..."
}

// isHelpFlag says whether a word asks for help.
func isHelpFlag(word string) bool { return word == "-h" || word == "--help" || word == "-help" }
