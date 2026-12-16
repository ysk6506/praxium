package model_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

func serverJudge(t *testing.T) model.IdentityJudge {
	t.Helper()
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	id, err := kernel.ParseID[model.ObjectTypeKind]("ot.physical_server")
	if err != nil {
		t.Fatal(err)
	}
	j, ok := reg.IdentityJudgeOf(id)
	if !ok {
		t.Fatal("the standard model has no judge for the server")
	}
	return j
}

const (
	serialKey = "pr.serialized.manufacturer+pr.serialized.serial_number"
	uuidKey   = "pr.physical_server.system_uuid"
	addrSign  = "management_address"
	hostSign  = "host_name"
	nameSign  = "name"
)

// [REQ-1700]
// Two objects that share a strong key of one line are the same; strong keys that differ are a conflict that wins over every sign; signs add up
// as 1 - the product of (1 - weight) and a score below the least one says nothing.
func TestJudgeIdentityTellsSameConflictPossiblySameAndNone(t *testing.T) {
	j := serverJudge(t)
	bySerial := model.IdentityFacts{Keys: map[string][]string{serialKey: {model.JoinKeyValue("acme", "SN-1")}}, Evidence: map[string][]string{addrSign: {"192.0.2.10"}}}
	byHost := model.IdentityFacts{Keys: map[string][]string{}, Evidence: map[string][]string{addrSign: {"192.0.2.10"}, hostSign: {"srv-1.example.test"}}}
	if v := j.Judge(bySerial, byHost); v.Kind != model.VerdictPossiblySame || v.Score != 0.5 || len(v.Matched) != 1 || v.Matched[0] != addrSign {
		t.Fatalf("the shared management address: %+v", v)
	}
	if v := j.Judge(byHost, bySerial); v.Kind != model.VerdictPossiblySame {
		t.Fatalf("the order of the two changed the verdict: %+v", v)
	}
	// two signs: host name (0.3) and name (0.2) alone do not reach the least score; with the address they do
	weak := model.IdentityFacts{Evidence: map[string][]string{hostSign: {"h"}, nameSign: {"n"}}}
	if v := j.Judge(weak, weak); v.Kind != model.VerdictNone || v.Score != 0.44 {
		t.Fatalf("host name and name alone: %+v", v)
	}
	// another serial in the same line is a conflict even with the same address
	other := model.IdentityFacts{Keys: map[string][]string{serialKey: {model.JoinKeyValue("acme", "SN-2")}}, Evidence: map[string][]string{addrSign: {"192.0.2.10"}}}
	if v := j.Judge(bySerial, other); v.Kind != model.VerdictConflict || len(v.Differing) != 1 {
		t.Fatalf("two serials: %+v", v)
	}
	// the same serial, or the same key of the line, is the same
	same := model.IdentityFacts{Keys: map[string][]string{serialKey: {model.JoinKeyValue("acme", "SN-1")}, uuidKey: {"u-1"}}}
	if v := j.Judge(bySerial, same); v.Kind != model.VerdictSame || v.Score != 1 {
		t.Fatalf("one serial: %+v", v)
	}
	// a key the table says never names the thing does not count: the host name of a server is in its Never list
	never := model.IdentityFacts{Keys: map[string][]string{"pr.physical_server.hostname": {"a"}}}
	if v := j.Judge(never, never); v.Kind != model.VerdictNone {
		t.Fatalf("a never key counted: %+v", v)
	}
	// a weak key of the line that matches (the MAC of the controller) is a sign of weight 0.9
	macA := model.IdentityFacts{Keys: map[string][]string{"is.bmc_mac": {"02:00:00:00:00:01"}}}
	if v := j.Judge(macA, macA); v.Kind != model.VerdictPossiblySame || v.Score != model.WeakKeyWeight {
		t.Fatalf("a weak key: %+v", v)
	}
}

// [REQ-1700]
// The evidence of the standard model is checked: a weight outside (0, 1] or an unknown key does not load.
func TestStandardEvidenceIsChecked(t *testing.T) {
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	defs.IdentityEquivalence = append([]model.IdentityEquivalence(nil), defs.IdentityEquivalence...)
	for i := range defs.IdentityEquivalence {
		if defs.IdentityEquivalence[i].Type == "ot.physical_server" {
			e := defs.IdentityEquivalence[i]
			e.Evidence = []model.IdentityEvidence{{ID: "x", Weight: 1.5, Keys: []string{"name"}}}
			defs.IdentityEquivalence[i] = e
		}
	}
	if _, err := model.NewRegistry(defs); err == nil {
		t.Fatal("a weight above 1 loaded")
	}
}

// [REQ-1710]
// A search asks for the signs that can make a candidate alone: of the standard signs of a server only the management address (the host name and the name
// make 0.44 together), and the keys it asks for are those of the lines and of that sign.
func TestTheSearchAsksForTheSignsThatCanMakeACandidateAlone(t *testing.T) {
	j := serverJudge(t)
	var got []string
	for _, ev := range j.SearchEvidence() {
		got = append(got, ev.ID)
	}
	if len(got) != 1 || got[0] != addrSign {
		t.Fatalf("signs %v", got)
	}
	keys := j.SearchKeys()
	has := func(k string) bool {
		for _, x := range keys {
			if x == k {
				return true
			}
		}
		return false
	}
	if !has(serialKey) || !has(uuidKey) || !has("is.bmc_mac") || !has("pr.addressable.primary_address") || has("pr.addressable.hostnames") || has("name") {
		t.Fatalf("keys %v", keys)
	}
	// two signs of 0.3 make 0.51 together and 0.3 alone: a pair that is a candidate has the first, so only the first is asked
	two := model.IdentityJudge{Evidence: []model.IdentityEvidence{{ID: "a", Weight: 0.3, Keys: []string{"x"}}, {ID: "b", Weight: 0.3, Keys: []string{"y"}}}}
	if n := len(two.SearchEvidence()); n != 1 {
		t.Fatalf("two signs of 0.3: %d asked, want the one that leaves under 0.5 (0.3 alone)", n)
	}
	three := model.IdentityJudge{Evidence: []model.IdentityEvidence{{ID: "a", Weight: 0.3}, {ID: "b", Weight: 0.3}, {ID: "c", Weight: 0.3}}}
	if n := len(three.SearchEvidence()); n != 2 {
		t.Fatalf("three signs of 0.3: %d asked, want 2 (the last two make 0.51)", n)
	}
	if n := len((model.IdentityJudge{}).SearchEvidence()); n != 0 {
		t.Fatalf("no signs: %d", n)
	}
}
