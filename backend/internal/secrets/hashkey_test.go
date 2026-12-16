package secrets_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

func newHashKey(seed uint64) *secrets.MasterKey {
	return secrets.GenerateHashKey(kernel.NewSeededBytes(seed))
}

// [REQ-1600]
func TestTheHashKeyIsAKeyOfItsOwnThatNothingElseCanTakeForAMasterKey(t *testing.T) {
	k := newHashKey(5)
	if !k.IsHashKey() || k.IsWebhookKey() || !strings.HasPrefix(k.ID(), "hk-") {
		t.Fatalf("the key says it is %q", k.ID())
	}
	back, err := secrets.ParseHashKey(k.Encode())
	if err != nil || back.ID() != k.ID() || !back.IsHashKey() {
		t.Fatalf("the key file does not read back: %v", err)
	}
	// each kind of key file is read by its own parser only
	_, err = secrets.ParseMasterKey(k.Encode())
	wantCode(t, err, secrets.CodeMasterKeyInvalid)
	_, err = secrets.ParseWebhookKey(k.Encode())
	wantCode(t, err, secrets.CodeMasterKeyInvalid)
	_, err = secrets.ParseHashKey(newKey(5).Encode())
	wantCode(t, err, secrets.CodeMasterKeyInvalid)
	_, err = secrets.ParseHashKey(secrets.GenerateWebhookKey(kernel.NewSeededBytes(5)).Encode())
	wantCode(t, err, secrets.CodeMasterKeyInvalid)
	// the service of the secrets refuses it as the master key
	r := newRig(t)
	_, err = r.serviceWith(t, secrets.StaticKey(k)).Create(ctx, secrets.CreateInput{ID: "one", Kind: secrets.KindPassword, Fields: passwordFields(),
		Scope: []string{"crm"}, AllowedHosts: []secrets.Address{dbAddress}})
	wantCode(t, err, secrets.CodeMasterKeyInvalid)
	if _, err := newKey(5).KeyedHash("kg", []byte("v")); err == nil {
		t.Errorf("a master key made a hash")
	}
}

// [REQ-1600]
func TestTheKeyedHashDependsOnTheKeyTheKGAndTheValueAndOnNothingElse(t *testing.T) {
	a, b := newHashKey(1), newHashKey(2)
	h := func(k *secrets.MasterKey, kg, v string) kernel.Hash {
		out, err := k.KeyedHash(kg, []byte(v))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if h(a, "kg_1", "value") != h(a, "kg_1", "value") {
		t.Errorf("the same key, KG and value give two hashes")
	}
	for name, other := range map[string]kernel.Hash{"another key": h(b, "kg_1", "value"), "another KG": h(a, "kg_2", "value"), "another value": h(a, "kg_1", "value!")} {
		if other == h(a, "kg_1", "value") {
			t.Errorf("%s gives the same hash", name)
		}
	}
	// the hash of the KG kg_1 and the value "x" is not the hash of the KG "kg_" and the value "1x": the id of the KG is a key, not a prefix
	if h(a, "kg_1", "x") == h(a, "kg_", "1x") {
		t.Errorf("a value moved into the id of the KG gives the same hash")
	}
}

// [REQ-1600]
func TestTheHashKeyIsNotInAnyTextThatShowsIt(t *testing.T) {
	k := newHashKey(9)
	var file struct{ Key string }
	if err := json.Unmarshal(k.Encode(), &file); err != nil || file.Key == "" {
		t.Fatalf("the key file has no key: %v", err)
	}
	raw, _ := base64.StdEncoding.DecodeString(file.Key)
	var log bytes.Buffer
	slog.New(slog.NewTextHandler(&log, nil)).Info("key", "key", k, "id", k.ID())
	shown := []string{fmt.Sprintf("%v|%s|%+v|%#v|%x|%d", k, k, k, k, k, k), log.String()}
	if out, err := json.Marshal(k); err == nil {
		shown = append(shown, string(out))
	}
	_, err := secrets.ParseHashKey([]byte(`{"format":"praxium-hash-key","version":1,"key_id":"hk-0","method":"aes-256-gcm","key":"` + file.Key + `"}`))
	shown = append(shown, fmt.Sprint(err))
	_, err = secrets.ParseHashKey([]byte(strings.Replace(string(k.Encode()), file.Key, "AAAA"+file.Key[4:], 1)))
	shown = append(shown, fmt.Sprint(err))
	for _, text := range shown {
		if strings.Contains(text, file.Key) || strings.Contains(text, string(raw)) || strings.Contains(text, fmt.Sprint(raw)) {
			t.Errorf("the key is in what is shown: %q", text)
		}
	}
}
