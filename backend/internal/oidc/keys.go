package oidc

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
)

// The algorithms a token may be signed with. The list is fixed: the algorithm a token names is looked up here and never taken on its
// word, "none" and the algorithms of a shared secret (HS256) are not in it, and a key is used only for the algorithm of its own type.
const (
	AlgRS256 = "RS256"
	AlgES256 = "ES256"
)

const (
	minRSABits = 2048
	maxRSABits = 8192
	// maxKeys is how many keys of a key set are read; the provider that publishes more is not one of ours.
	maxKeys = 64
)

// jwk is one key of a key set, as it is published.
type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// verifyingKey is a public key that can check a signature of one algorithm.
type verifyingKey struct {
	kid string
	alg string
	pub crypto.PublicKey
}

// parseKeySet reads a JSON Web Key Set. A key of a type or a curve this package does not verify with is left out, and so is one that is
// not for signatures or is too weak; the key set is an error only when it is not a key set at all.
func parseKeySet(data []byte) ([]verifyingKey, error) {
	var doc struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var out []verifyingKey
	for i, raw := range doc.Keys {
		if i >= maxKeys {
			break
		}
		var k jwk
		if json.Unmarshal(raw, &k) != nil || (k.Use != "" && k.Use != "sig") {
			continue
		}
		if vk, ok := k.verifying(); ok {
			out = append(out, vk)
		}
	}
	return out, nil
}

func (k jwk) verifying() (verifyingKey, bool) {
	switch k.Kty {
	case "RSA":
		return k.rsaKey()
	case "EC":
		return k.ecKey()
	}
	return verifyingKey{}, false
}

// rsaKey is an RSA key for RS256 of a size that is neither weak nor a way to make the server spend time.
func (k jwk) rsaKey() (verifyingKey, bool) {
	n, e := b64Int(k.N), b64Int(k.E)
	if n == nil || e == nil || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 || e.Bit(0) == 0 {
		return verifyingKey{}, false
	}
	if bits := n.BitLen(); bits < minRSABits || bits > maxRSABits || (k.Alg != "" && k.Alg != AlgRS256) {
		return verifyingKey{}, false
	}
	return verifyingKey{kid: k.Kid, alg: AlgRS256, pub: &rsa.PublicKey{N: n, E: int(e.Int64())}}, true
}

// ecKey is a P-256 key for ES256 whose point is on the curve.
func (k jwk) ecKey() (verifyingKey, bool) {
	if k.Crv != "P-256" || (k.Alg != "" && k.Alg != AlgES256) {
		return verifyingKey{}, false
	}
	x, y := b64Fixed(k.X, 32), b64Fixed(k.Y, 32)
	if x == nil || y == nil {
		return verifyingKey{}, false
	}
	point := append(append([]byte{4}, x...), y...)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point) // refuses a point that is not on the curve
	if err != nil {
		return verifyingKey{}, false
	}
	return verifyingKey{kid: k.Kid, alg: AlgES256, pub: pub}, true
}

func b64Int(s string) *big.Int {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) == 0 {
		return nil
	}
	return new(big.Int).SetBytes(raw)
}

func b64Fixed(s string, n int) []byte {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) != n {
		return nil
	}
	return raw
}
