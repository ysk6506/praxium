package ingest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// The values here are made up. Every helper of this file starts with smk and declares no method.

const (
	smkPassword = "smk-pw-6e1f0a93"  // fifteen bytes: taken out of rows and of words
	smkShort    = "abcdefg"          // seven bytes: taken out of words only
	smkUser     = "svc_reader_smk"   // a name: taken out of words only
	smkTiny     = "usr"              // three bytes: taken out of nothing
	smkEscaped  = `p<w>"&q\ue9-long` // a value whose shapes in JSON and in an address are other texts
)

// smkHas is whether the list has the text.
func smkHas(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}

// [REQ-744] [REQ-746]
// The rows lose the secret's own fields of eight bytes and more, never a name; the words a person reads lose the fields and
// the names of four bytes and more. Both sets hold no value twice, the longer first.
func TestSmkTheRowsLoseTheSecretFieldsOfEightBytesAndTheWordsLoseTheNamesToo(t *testing.T) {
	row := RowMaskForms([]string{smkPassword, smkShort})
	if !smkHas(row, smkPassword) || smkHas(row, smkShort) || smkHas(row, smkUser) {
		t.Errorf("the set of the rows: %d texts", len(row))
	}
	wide := WideMaskForms([]string{smkPassword, smkShort}, []string{smkUser, smkTiny})
	if !smkHas(wide, smkPassword) || !smkHas(wide, smkShort) || !smkHas(wide, smkUser) || smkHas(wide, smkTiny) {
		t.Errorf("the set of the words: %d texts", len(wide))
	}
	for _, set := range [][]string{row, wide} {
		seen := map[string]bool{}
		for i, s := range set {
			if seen[s] || len(s) < MinMaskBytes || (i > 0 && len(set[i-1]) < len(s)) {
				t.Errorf("the set is not distinct, long enough and the longer first at %d", i)
			}
			seen[s] = true
		}
	}
	rows, words := NewSecretMask(row), NewSecretMask(wide)
	text := "a " + smkPassword + " b " + smkShort + " c " + smkUser + " d " + smkTiny
	if got, hit := rows.Clean(text); !hit || got != "a *** b "+smkShort+" c "+smkUser+" d "+smkTiny {
		t.Errorf("a row: %q", got)
	}
	if got, hit := words.Clean(text); !hit || got != "a *** b *** c *** d "+smkTiny {
		t.Errorf("the words: %q", got)
	}
	if MinMaskBytes != 4 || MinRowMaskBytes != 8 {
		t.Errorf("the lengths are %d and %d", MinMaskBytes, MinRowMaskBytes)
	}
}

// [REQ-690] [REQ-746]
// A mask takes every shape of a value out (as it is, escaped as a query and a path, the four base64, the two JSON texts), the
// longest first, and prints as the mark alone in every way. A mask of no text is nil and takes nothing out.
func TestSmkAMaskTakesEveryShapeOutAndPrintsAsTheMarkOnly(t *testing.T) {
	b := []byte(smkEscaped)
	shapes := []string{smkEscaped, url.QueryEscape(smkEscaped), url.PathEscape(smkEscaped), base64.StdEncoding.EncodeToString(b),
		base64.RawStdEncoding.EncodeToString(b), base64.URLEncoding.EncodeToString(b), base64.RawURLEncoding.EncodeToString(b)}
	inJSON, err := json.Marshal(map[string]string{"v": smkEscaped})
	if err != nil {
		t.Fatal(err)
	}
	shapes = append(shapes, string(inJSON))
	m := NewSecretMask(MaskForms([]string{smkEscaped}))
	for _, s := range shapes {
		got, hit := m.Clean("[" + s + "]")
		if !hit || strings.Contains(got, smkEscaped) || (!strings.HasPrefix(got, "[***") && got != `[{"v":"***"}]`) {
			t.Errorf("a shape was left: %q", got)
		}
	}
	if forms := MaskJSONForms(smkEscaped); len(forms) != 2 || forms[0] == forms[1] || !strings.Contains(forms[0], "\\u003c") || !strings.Contains(forms[1], "<") {
		t.Errorf("the shapes in a JSON text: %q", forms)
	}
	printed := fmt.Sprintf("%v %+v %#v %s %d %q", m, m, m, m, m, m) + m.String() + m.GoString()
	asText, err := m.MarshalText()
	data, jerr := json.Marshal(struct{ M *SecretMask }{m})
	if err != nil || jerr != nil {
		t.Fatal(err, jerr)
	}
	printed += string(asText) + string(data)
	for _, s := range shapes[:7] {
		if strings.Contains(printed, s) {
			t.Fatalf("a mask printed a value: %s", printed)
		}
	}
	if !strings.Contains(printed, MaskedValue) {
		t.Errorf("the mask prints %q", printed)
	}
	var none *SecretMask
	if NewSecretMask(MaskForms([]string{smkTiny, ""})) != nil || NewSecretMask(nil) != nil {
		t.Error("a mask of no text is not nil")
	}
	if got, hit := none.Clean("x " + smkPassword); hit || got != "x "+smkPassword {
		t.Errorf("no mask took something out: %q", got)
	}
	if got, hit := m.Clean(""); hit || got != "" {
		t.Errorf("the empty text: %q", got)
	}
}

// [REQ-690] [REQ-746]
// A record loses the values at every depth, in the texts and in the numbers (a number that held one becomes the text it is), and
// the mask tells how many texts had one; a true, a nil and a number without one stay as they were. No mask leaves the record.
func TestSmkARecordLosesTheValuesAtEveryDepthAndTellsHowMany(t *testing.T) {
	m := NewSecretMask(MaskForms([]string{"12345678"}))
	rec := map[string]any{"a": json.Number("9123456789"), "b": json.Number("42"), "c": []any{map[string]any{"d": "x12345678y"}, true, nil},
		"e": "MTIzNDU2Nzg=", "f": "plain"}
	got, n := m.CleanRecord(rec)
	out := got.(map[string]any)
	if out["a"] != "9***9" || out["b"] != json.Number("42") || out["c"].([]any)[0].(map[string]any)["d"] != "x***y" || out["c"].([]any)[1] != true ||
		out["c"].([]any)[2] != nil || out["e"] != "***" || out["f"] != "plain" || n != 3 {
		t.Errorf("%v, %d texts", out, n)
	}
	var none *SecretMask
	same := map[string]any{"a": "12345678"}
	if got, n := none.CleanRecord(same); n != 0 || got.(map[string]any)["a"] != "12345678" {
		t.Errorf("no mask changed a record: %v", got)
	}
	if got, n := m.CleanRecord("12345678"); got != "***" || n != 1 {
		t.Errorf("a text alone: %v %d", got, n)
	}
}
