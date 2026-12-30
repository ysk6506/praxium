package main

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
)

// The KG built from nothing that the comparison test of ADR-0265 holds the kept one against. Within one source the value of the record that was opened last (read new or
// changed) wins (ADR-0264 decision 1), so the new KG is given the server records in the order in which they were last opened in the kept one; every other thing it reads once.

// cvgOpened is a server record as the main KG last read it, and the number of the read that found it new or changed.
type cvgOpened struct {
	content string
	at      int
}

// records are the server records the data holds for a source; the third source has none whose order matters.
func (d cvgData) records(source string) []cvgRecord {
	var all []cvgRecord
	switch source {
	case "src_a":
		all = d.a
	case "src_b":
		all = d.b
	}
	return slices.DeleteFunc(slices.Clone(all), func(r cvgRecord) bool { return d.gone[r.asset] })
}

// read reads a source into the main KG and notes which of its server records the read opened.
func (c *cvgCase) read(t *testing.T, source string) {
	t.Helper()
	c.s.cvgRun(t, "main", source)
	c.reads++
	for asset := range c.data.gone {
		if c.data.gone[asset] {
			delete(c.opened, source+"/"+asset) // a record that comes back is opened anew
		}
	}
	for _, r := range c.data.records(source) {
		id, content := source+"/"+r.asset, fmt.Sprintf("%+v", r)
		if c.opened[id].content != content {
			c.opened[id] = cvgOpened{content: content, at: c.reads}
		}
	}
}

// openedBy is the data with only the server records of a source that were last opened no later than the read.
func (c *cvgCase) openedBy(source string, read int) cvgData {
	d := c.data
	keep := func(of string, all []cvgRecord) []cvgRecord {
		if of != source {
			return all
		}
		return slices.DeleteFunc(slices.Clone(all), func(r cvgRecord) bool { return c.opened[source+"/"+r.asset].at > read })
	}
	d.a, d.b = keep("src_a", d.a), keep("src_b", d.b)
	return d
}

// openings are the reads that last opened the records of a source, in order; a source without server records is read once.
func (c *cvgCase) openings(source string) []int {
	var out []int
	for _, r := range c.data.records(source) {
		out = append(out, c.opened[source+"/"+r.asset].at)
	}
	slices.Sort(out)
	if len(out) == 0 {
		return []int{c.reads}
	}
	return slices.Compact(out)
}

// build makes a new KG that the three sources are read into from nothing, and gives its name.
func (c *cvgCase) build(t *testing.T) string {
	t.Helper()
	return c.buildIn(t, "src_a", "src_b", "src_c")
}

// buildIn is build with the sources read in the order given.
func (c *cvgCase) buildIn(t *testing.T, order ...string) string {
	t.Helper()
	c.kgs++
	name := fmt.Sprintf("ref%d", c.kgs)
	if a := c.s.splCall(t, http.MethodPost, "/v1/kgs", splKeyOf("kg"), `{"name":"`+name+`","role":"test"}`); a.status != http.StatusCreated {
		t.Fatalf("make the KG: %d %s", a.status, a.text)
	}
	for _, source := range order {
		for _, read := range c.openings(source) {
			c.s.cvgPublish(c.openedBy(source, read))
			c.s.cvgRun(t, name, source)
		}
	}
	c.s.cvgPublish(c.data)
	return name
}
