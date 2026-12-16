package pgsource

import (
	"fmt"
	"io"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The values of the secret of the source are taken out of what a read gives, by the rule the HTTP adapter keeps (ADR-0100,
// ADR-0157) and with the functions of core.ingest that it uses too:
//   - a row (its values, and so its natural key) loses the password when it has ingest.MinRowMaskBytes or more, before the row is
//     made; a user name in the data stays, as data;
//   - the token of a page is not given when the key it holds has the password or the user name (ingest.MinMaskBytes or more), so
//     that the storage of the state never keeps them: a read that goes on from that page starts from the beginning;
//   - the words of the server that an error carries to the person who asked (Detail) lose the password and the user name.
// The other words of this adapter (the messages of the errors, the reasons of the events and of the end of a dataset) are fixed
// texts that no value of the source reaches (ADR-0093), so they are not looked at: taking a common user name out of them would
// only break them.

// secretMasks are the two sets of texts of one read: row for the rows, wide for the words a person reads and the tokens. The zero
// value takes nothing out.
type secretMasks struct {
	row  *ingest.SecretMask
	wide *ingest.SecretMask
}

func (secretMasks) String() string               { return secrets.Redacted }
func (secretMasks) GoString() string             { return secrets.Redacted }
func (secretMasks) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, secrets.Redacted) }
func (secretMasks) MarshalText() ([]byte, error) { return []byte(secrets.Redacted), nil }

// holds tells whether one of the texts has a value of the wide set.
func (m secretMasks) holds(texts ...string) bool {
	for _, t := range texts {
		if _, hit := m.wide.Clean(t); hit {
			return true
		}
	}
	return false
}

// cleanErr is the error with the values taken out of the words of the server it carries for the person who asked. The kind, the
// class, the message and what is under the error stay as they were.
func (m secretMasks) cleanErr(err error) error {
	se, ok := ingest.SourceErrorOf(err)
	if !ok {
		// an error that is not the adapter's own may carry the words of the server: the cause a run keeps loses the values of the secret (ADR-0238)
		if _, hit := m.wide.Clean(err.Error()); hit {
			return ingest.WithCauseMask(err, m.wide)
		}
		return err
	}
	if se.Detail == "" {
		return err
	}
	detail, hit := m.wide.Clean(se.Detail)
	if !hit {
		return err
	}
	return se.WithDetail(detail)
}

// tokenLeftReason is what the event of a page that goes without its token says. It names no value.
const tokenLeftReason = "the page has no token: the natural key of its last row has a value of the secret of the source"
