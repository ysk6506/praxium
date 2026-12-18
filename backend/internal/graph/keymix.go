package graph

import "crypto/sha256"

// KeySignatureSize is the size of the signature the identification index keeps of a key.
const KeySignatureSize = 16

// MaxKeyContexts is how many contexts one key may begin with (ADR-0262): the first is the context of the index and each of the others is mixed into the signature.
const MaxKeyContexts = 3

// keyContextTag names what the hash of a parent of a context is for, so that no other hash of the unit is the same bytes.
const keyContextTag = "praxium.keyctx.v1"

// ParentMix is what the parent of the context number branch (2 the second, 3 the third) puts into the signature of a key: the first 16 bytes of the hash of the branch and of the
// id of the parent. The id is used and not the number of the parent because an id stays the same when a run is computed again.
func ParentMix(branch int, parent string) []byte {
	h := sha256.New()
	h.Write([]byte(keyContextTag))
	h.Write([]byte{0x1f, byte(branch), 0x1f})
	h.Write([]byte(parent))
	return h.Sum(nil)[:KeySignatureSize]
}

func xor16(a, b []byte) []byte {
	out := make([]byte, KeySignatureSize)
	for i := range out {
		out[i] = a[i] ^ b[i]
	}
	return out
}

// MixKeySignature is the signature of a key that has several contexts (ADR-0262): the signature of its shape and values, with the mix of each parent of the contexts after the
// first (ParentMix, the first of them is the second context) taken in by exclusive or, in the order of the key. The number of the first parent is the context of the index
// (ctx_no), which has room for one, so the others go into the signature: two keys that differ in any parent are two keys. The mix is taken in this way so that it can be taken
// out and another put in without the signature of the shape and values (RekeyParent): that is what a merge of the parents does to the lines of their children (ADR-0263).
// The database makes the same of the same bytes (sigSQL of the package pgingest).
func MixKeySignature(sig []byte, parents []string) []byte {
	if len(parents) == 0 {
		return sig
	}
	out := append([]byte(nil), sig...)
	for i, p := range parents {
		out = xor16(out, ParentMix(i+2, p))
	}
	return out
}

// RekeyParent is the signature of a key whose parent of the context number branch (2 or 3) is another one: the signature the key has with the parent from, made into the
// signature it has with the parent to. A signature that was not made with the parent from is made into another that no key has (the mixes are hashes).
func RekeyParent(sig []byte, branch int, from, to string) []byte {
	return xor16(xor16(sig, ParentMix(branch, from)), ParentMix(branch, to))
}
