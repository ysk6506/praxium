package ingest

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-1604]
// The known limit of ADR-0244: the digest kept of a raw record is the SHA-256 of its fields with no key, so anyone who has the digest
// can compare a guess with it. A change that keys it has to change the requirement too.
func TestHlpTheDigestOfARawRecordIsAnUnkeyedSHA256(t *testing.T) {
	fields := map[string]string{"serial": "SN-1", "note": "synthetic"}
	got, err := rowHash(Row{Key: "SN-1", Fields: fields})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := kernel.Encode(fields)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(encoded)
	if got != hex.EncodeToString(want[:]) {
		t.Errorf("the digest is %s, want the plain SHA-256 %x", got, want)
	}
}
