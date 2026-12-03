package httpsource

import "github.com/ysk6506/praxium/backend/internal/ingest"

// The shapes, the lengths and the taking out of the values of the secrets are the ones core.ingest has for every adapter that reads
// with a secret (ADR-0157); the names here are what the tests of this package and its own code call them.

// minMaskBytes is the length under which a value is not taken out of a text (ADR-0097).
const minMaskBytes = ingest.MinMaskBytes

// maskForms lists the shapes the values of a secret may come back in (ingest.MaskForms).
func maskForms(values []string) []string { return ingest.MaskForms(values) }

// jsonTexts are the shapes a value takes inside a JSON text (ingest.MaskJSONForms).
func jsonTexts(v string) []string { return ingest.MaskJSONForms(v) }

// clean takes the values of the secrets out of a text and tells whether there was any.
func (m maskSet) clean(text string) (string, bool) { return m.repl.Clean(text) }

// clean is a text of what the adapter gives out (a path, a header, a sentence) with the values of the open secrets taken out,
// the user name and the client id among them: it is for the records of what happened, which a person reads.
func (rn *run) clean(text string) string {
	out, hit := rn.signer.wide.clean(text)
	if hit {
		rn.cleaned++
	}
	return out
}

// cleanValue takes the values of the secret's own fields out of a record the source gave, at every depth, before the record is
// made into a row, and those only (ADR-0100): a row is data and its key is made of it, so a user name or a client id that the
// data has too must stay. It changes the record, which is the adapter's own. A number that held one becomes the text it is.
func (rn *run) cleanValue(v any) any {
	out, n := rn.signer.mask.repl.CleanRecord(v)
	rn.cleaned += n
	return out
}

// cleanNames takes the values out of the names and values of a record of an exchange.
func (rn *run) cleanNames(list []ingest.NameValue) []ingest.NameValue {
	if len(list) == 0 {
		return list
	}
	out := make([]ingest.NameValue, len(list))
	for i, nv := range list {
		nv.Name, nv.Value = rn.clean(nv.Name), rn.clean(nv.Value)
		out[i] = nv
	}
	return out
}

// tokenLeft is the kind of the event that says a token was not given with its page.
const tokenLeft = ingest.EventTokenLeft

// safeToken is the token of a page, or nothing when the cursor or the token holds a value of an open secret: the source put
// it there, and the token would carry it into the storage. The page goes without a token and a read that goes on from
// it starts again from the first page (ADR-0097). One event says so, in words that hold no value.
func (rn *run) safeToken(tok []byte, cursor string) []byte {
	if _, hit := rn.signer.wide.clean(cursor); !hit {
		if _, hit = rn.signer.wide.clean(string(tok)); !hit {
			return tok
		}
	}
	rn.emit(ingest.Event{Kind: tokenLeft, Reason: "the page has no token: the source put a value of the secret in the cursor"})
	return nil
}
