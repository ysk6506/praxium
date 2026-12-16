package secrets

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The hash key of an installation (ADR-0244). The contents of the rows of a KG are hashed with it where a value is confidential: the hash
// of such a value is HMAC-SHA-256 under a key nobody but the installation holds, so that whoever reads the hashes cannot guess a value and
// check the guess. It is a key file of its own (purpose ingest_hash), neither the master key nor the key of the webhooks: it wraps nothing, so
// the process that hashes needs this file and no secret of a source, and a process that has the master key cannot make a hash with it.
// The key of one KG is derived from it (KeyedHash), so a KG's hashes do not tell what another KG holds.
const (
	purposeHash   = "ingest_hash"
	hashKeyFormat = "praxium-hash-key"
	labelHashKey  = "praxium-secrets/1/hash-key-id"
	// labelKGKey is what the key of a KG is derived under; a change of it is a new generation of the hash (graph.HashKeyInstall).
	labelKGKey = "praxium.content-hash-key.v2/"
)

// hashKeyID is the id of a hash key: "hk-" and the first 16 hex digits of the SHA-256 of its own label and the key, so the id of a hash key is
// never that of a master key or of a webhook key.
func hashKeyID(raw []byte) string {
	sum := sha256.Sum256(append([]byte(labelHashKey), raw...))
	return "hk-" + hex.EncodeToString(sum[:8])
}

func newHashKey(raw []byte) *MasterKey {
	key := append([]byte(nil), raw...)
	return &MasterKey{id: hashKeyID(key), get: func() []byte { return key }, purpose: purposeHash}
}

// GenerateHashKey makes a new hash key of 32 bytes from src.
func GenerateHashKey(src kernel.ByteSource) *MasterKey {
	raw := make([]byte, keyLen)
	src.Fill(raw)
	k := newHashKey(raw)
	wipe(raw)
	return k
}

// ParseHashKey reads the key file of the hash key. A master key file or a webhook key file is not one, and the other way round.
func ParseHashKey(data []byte) (*MasterKey, error) {
	return parseKeyFile(data, hashKeyFormat, "hash key", newHashKey)
}

// IsHashKey says whether the key is the hash key of an installation.
func (k *MasterKey) IsHashKey() bool { return k != nil && k.purpose == purposeHash }

// KeyedHash is HMAC-SHA-256 of data under the key of the KG kg, which is derived from this key (HMAC of the id of the KG under it). The key itself
// does not leave the value: only the result does. It is for a hash key; any other key refuses.
func (k *MasterKey) KeyedHash(kg string, data []byte) (kernel.Hash, error) {
	if !k.IsHashKey() {
		return kernel.Hash{}, kernel.Errorf(CodeMasterKeyInvalid, "the key given is not a hash key")
	}
	derive := hmac.New(sha256.New, k.bytes())
	_, _ = derive.Write([]byte(labelKGKey + kg))
	kgKey := derive.Sum(nil)
	defer wipe(kgKey)
	mac := hmac.New(sha256.New, kgKey)
	_, _ = mac.Write(data)
	var out kernel.Hash
	copy(out[:], mac.Sum(nil))
	return out, nil
}
