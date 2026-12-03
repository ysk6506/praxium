package pgsource

import (
	"net/url"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// account is the user name and the password of the opened secret, as the two texts the connection is made from.
type account struct {
	user     string
	password string
}

// accountOf reads the account out of an opened password secret. It is the one place of this package that reveals a
// value of a secret (a test of the sources keeps it so), and the values live only as long as the connection
// configuration that is built from them and the masks of the read (masksOf), which end with the read.
func accountOf(opened *secrets.Opened) (account, *ingest.SourceError) {
	if opened.Kind() != secrets.KindPassword {
		return account{}, ingest.NewSourceError(ingest.SrcSecretUnusable, "the secret is not a password secret (a postgres source needs a user name and a password)", nil)
	}
	user, okUser := opened.Value("username")
	pass, okPass := opened.Value("password")
	if !okUser || !okPass {
		return account{}, ingest.NewSourceError(ingest.SrcSecretUnusable, "the secret has no user name or no password", nil)
	}
	a := account{user: user.Reveal(), password: pass.Reveal()}
	if a.user == "" || a.password == "" {
		return account{}, ingest.NewSourceError(ingest.SrcSecretUnusable, "the secret has an empty user name or an empty password (a connection with no password is not made)", nil)
	}
	if controlIn(a.user, a.password) {
		return account{}, ingest.NewSourceError(ingest.SrcSecretUnusable, "the user name or the password of the secret has a control character", nil)
	}
	return a, nil
}

// masksOf makes the two sets of texts a read takes out of what it gives (ADR-0157, by the rule of ADR-0100 that the HTTP adapter
// keeps too): the rows lose the password, and the words a person reads lose the password and the user name. The password is the
// secret's own field, and it is also looked for as a connection string writes it (connStringForms), since a source may keep a
// connection string of its own server in its data. The user name is a name: a row that has it keeps it.
func masksOf(a account) secretMasks {
	secret := append([]string{a.password}, connStringForms(a.password)...)
	names := []string{a.user}
	return secretMasks{row: ingest.NewSecretMask(ingest.RowMaskForms(secret)), wide: ingest.NewSecretMask(ingest.WideMaskForms(secret, names))}
}

// connStringForms are the shapes a password takes inside a connection string of PostgreSQL that the shapes of ingest.MaskForms do
// not cover: the value of a keyword with its quote and backslash escaped (password='...'), and the password of the user part of a
// URI (postgresql://user:password@host), which keeps some characters that a query escapes and escapes some that a path keeps.
func connStringForms(password string) []string {
	var out []string
	if quoted := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(password); quoted != password {
		out = append(out, quoted)
	}
	if user := strings.TrimPrefix(url.UserPassword("", password).String(), ":"); user != password {
		out = append(out, user)
	}
	return out
}
