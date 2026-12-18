package graph

import "crypto/sha256"

// KeySignatureSize is the size of the signature the identification index keeps of a key.
const KeySignatureSize = 16

// MixKeySignature is the signature of a key that has several contexts (ADR-0262): the signature of its shape and values, mixed with the ids of
// the parents of the contexts after the first (in the order of the key). The number of the first parent is the context of the index (ctx_no), which has
// room for one, so the others go into the signature: two keys that differ in any parent are two keys. The ids are used and not the numbers of the
// parents because an id stays the same when a run is computed again. The database makes the same of the same bytes (sigSQL of the package pgingest).
func MixKeySignature(sig []byte, parents []string) []byte {
	if len(parents) == 0 {
		return sig
	}
	h := sha256.New()
	h.Write(sig)
	for _, p := range parents {
		h.Write([]byte{0x1f})
		h.Write([]byte(p))
	}
	return h.Sum(nil)[:KeySignatureSize]
}
