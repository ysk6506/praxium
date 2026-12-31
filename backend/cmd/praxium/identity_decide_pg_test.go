package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// The decisions of the identity tests: a decision is written as a person's is, as a new revision of the item of the exceptions of the type, a proposal that the one person of
// the server merges. A row is made of what the reference model has (the two ids, the strong keys under each); the representative records are the server's to fill in.

const idwItem = "/v1/identity-exceptions"

// idwSend is a call with the headers it needs, waiting while the server says the account calls too often.
func (w *idwWorld) idwSend(method, path, match, body string) irwAnswer {
	t := w.t
	t.Helper()
	for i := 0; i < 60; i++ {
		_, _ = w.s.clock.Advance(200 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), patienceTime(t, 20*time.Second))
		req, err := http.NewRequestWithContext(ctx, method, w.s.base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+fakeToken)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if match != "" {
			req.Header.Set("If-Match", match)
		}
		if method == http.MethodPost {
			req.Header.Set("Idempotency-Key", splKeyOf("ix"))
		}
		resp, err := irwClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusTooManyRequests {
			a := irwAnswer{status: resp.StatusCode, header: resp.Header, text: string(raw)}
			_ = json.Unmarshal(raw, &a.doc)
			return a
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("%s %s: the server kept answering that it had too many requests", method, path)
	return irwAnswer{}
}

// idwRow is a row of the document as the server reads it.
func idwRow(d idmDecision) map[string]any {
	keys := []map[string]string{}
	for _, o := range d.pair {
		for _, k := range d.keys[o] {
			if k.scheme == "M" {
				continue // a weak key is not kept in a row
			}
			name, value := idwStrong(k)
			keys = append(keys, map[string]string{"object": o, "scheme": name, "value": value})
		}
	}
	row := map[string]any{"pair": d.pair[:], "verdict": d.verdict, "reason": "a person says so", "keys": keys}
	if d.verdict == "same" {
		row["survivor"] = d.survivor
	}
	return row
}

// write makes the item of the exceptions of the servers hold the rows, and gives the answer.
func (w *idwWorld) write(rows []idmDecision) irwAnswer {
	w.t.Helper()
	list := []map[string]any{}
	for _, d := range rows {
		list = append(list, idwRow(d))
	}
	slices.SortFunc(list, func(a, b map[string]any) int {
		return slices.Compare(a["pair"].([]string), b["pair"].([]string))
	})
	body, err := json.Marshal(map[string]any{"type": "PhysicalServer", "rows": list})
	if err != nil {
		w.t.Fatal(err)
	}
	got := w.idwSend(http.MethodGet, idwItem+"/PhysicalServer", "", "")
	if got.status == http.StatusNotFound {
		return w.idwSend(http.MethodPost, idwItem, "", string(body))
	}
	return w.idwSend(http.MethodPut, idwItem+"/PhysicalServer", got.header.Get("ETag"), string(body))
}

// decision is the row of a verdict about two objects the model has records under now. The survivor of a same is the first.
func (w *idwWorld) decision(verdict, a, b string) idmDecision {
	d := w.model.decisionOf(a, b, verdict, a)
	for o, keys := range d.keys {
		d.keys[o] = slices.DeleteFunc(keys, func(k idmKey) bool { return k.scheme == "M" })
	}
	return d
}

// decide writes a new row (or the row of the pair with another verdict). A row that contradicts the rows there are has to be refused with its code (ADR-0266 decision 5);
// every other one has to be taken, and the model takes it too.
func (w *idwWorld) decide(verdict, a, b string) {
	t := w.t
	t.Helper()
	d := w.decision(verdict, a, b)
	rows := slices.DeleteFunc(slices.Clone(w.model.dec), func(x idmDecision) bool { return x.pair == d.pair })
	w.note("decide %s {%s} {%s}, survivor the first", verdict, idwRecords(w.model.under(a)), idwRecords(w.model.under(b)))
	refusal := idmRefusal(rows, d)
	got := w.write(append(rows, d))
	if refusal != "" {
		if got.status != http.StatusUnprocessableEntity || !strings.Contains(got.text, refusal) {
			t.Fatalf("a row that contradicts the rows there are has to be refused with %s, got %d %s", refusal, got.status, got.text)
		}
		return
	}
	idwTaken(t, got)
	w.model.dec = append(rows, d)
	w.computeModel()
}

func idwTaken(t *testing.T, got irwAnswer) {
	t.Helper()
	if got.status != http.StatusOK && got.status != http.StatusCreated {
		t.Fatalf("the decision was not taken: %d %s", got.status, got.text)
	}
}

// withdraw takes the row of a pair away: nothing is said of the two any more.
func (w *idwWorld) withdraw(a, b string) {
	t := w.t
	t.Helper()
	if a > b {
		a, b = b, a
	}
	before := len(w.model.dec)
	w.model.drop(a, b)
	if len(w.model.dec) == before {
		t.Fatalf("no row of %s and %s to withdraw", a, b)
	}
	w.note("withdraw the row of %s and %s", a, b)
	idwTaken(t, w.write(w.model.dec))
	w.computeModel()
}

// id is the object the model has a record under.
func (w *idwWorld) id(name string) string {
	w.t.Helper()
	if m := w.model.mem[name]; m != nil {
		return m.cur
	}
	if m := w.children.mem[name]; m != nil {
		return m.cur
	}
	w.t.Fatalf("the model has no record %s", name)
	return ""
}
