package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The reference model against the program the design was checked with (ADR-0266 "모델 프로그램"): the orders of operations and what that program expects after each of them
// are kept in a file (testdata/identity_model.jsonl, made by the program with seed 7: record sets and deletes, decisions of same and different and their withdrawal, keys S, U
// and M with two or three values). The program orders keys of one scheme by their text and names an id by its key, and so does the replay. The program does not have the one
// sentence of decision 3 that keeps a side of a decision of different from the id of the other object, so the replay leaves it out; the properties of the model with it are
// held by identity_model_random_test.go. To check many more orders, give another file: -idm.fixture=<path>.
var idmFixture = flag.String("idm.fixture", "testdata/identity_model.jsonl", "the orders of operations the reference model is replayed against")

type idmStep struct {
	Op       string              `json:"op"`
	R        string              `json:"r"`
	Keys     json.RawMessage     `json:"keys"`
	A        string              `json:"a"`
	B        string              `json:"b"`
	Verdict  string              `json:"verdict"`
	Survivor string              `json:"survivor"`
	Reps     map[string][]string `json:"reps"`
	View     string              `json:"view"`
}

func idmTextKey(s string) idmKey { return idmKey{scheme: s[:1], value: s[1:]} }

func idmPlain() *idmModel {
	return idmNew(func(k idmKey) string { return "<" + k.scheme + k.value + ">" }, func(k idmKey) string { return k.scheme + k.value })
}

// set gives a record its keys, written as their schemes and values.
func (m *idmModel) set(name string, keys ...string) {
	r := idmRec{}
	for _, k := range keys {
		r.keys, r.declared = append(r.keys, idmTextKey(k)), append(r.declared, k)
	}
	m.recs[name] = r
}

func (m *idmModel) drop(a, b string) {
	m.dec = slices.DeleteFunc(m.dec, func(d idmDecision) bool { return d.pair == [2]string{a, b} })
}

func (m *idmModel) replay(t *testing.T, s idmStep) {
	t.Helper()
	switch s.Op {
	case "set":
		var keys []string
		if err := json.Unmarshal(s.Keys, &keys); err != nil {
			t.Fatal(err)
		}
		m.set(s.R, keys...)
	case "delete":
		delete(m.recs, s.R)
	case "withdraw":
		m.drop(s.A, s.B)
	case "decide":
		var keys map[string][]string
		if err := json.Unmarshal(s.Keys, &keys); err != nil {
			t.Fatal(err)
		}
		d := idmDecision{pair: [2]string{s.A, s.B}, verdict: s.Verdict, survivor: s.Survivor, reps: s.Reps, keys: map[string][]idmKey{}}
		for o, list := range keys {
			for _, k := range list {
				d.keys[o] = append(d.keys[o], idmTextKey(k))
			}
		}
		m.dec = append(m.dec, d)
	default:
		t.Fatalf("unknown operation %q", s.Op)
	}
}

// view is the state as the program writes it: each record with its object and the id before a merge, then the open objects.
func (m *idmModel) view() string {
	var mem, open []string
	for name, x := range m.mem {
		mem = append(mem, name+"="+x.cur+"/"+x.pre)
	}
	for id, o := range m.objs {
		if o.open {
			open = append(open, id)
		}
	}
	sort.Strings(mem)
	sort.Strings(open)
	return strings.Join(mem, ";") + "|" + strings.Join(open, " ")
}

// [REQ-2040]
func TestIdentityModelAgreesWithTheProgramTheDesignWasCheckedWith(t *testing.T) {
	f, err := os.Open(*idmFixture)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	bad, total := 0, 0
	for lines.Scan() {
		var steps []idmStep
		if err := json.Unmarshal(lines.Bytes(), &steps); err != nil {
			t.Fatal(err)
		}
		total++
		m := idmPlain()
		m.asProgram = true
		for i, s := range steps {
			m.replay(t, s)
			m.compute()
			if got := m.view(); got != s.View {
				if bad++; bad <= 3 {
					t.Errorf("order %d, operation %d: the model gives\n  %s\nand the program\n  %s\nthe order: %s", total, i, got, s.View, lines.Text())
				}
				break
			}
		}
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	if bad > 0 {
		t.Fatalf("%d of %d orders differ", bad, total)
	}
}
