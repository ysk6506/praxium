package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	cvgEndLink    = regexp.MustCompile(`^(- kept: |\+ built:) link (\S+) (\{[^}]*\}) -> (\{[^}]*\}) .* refs=\[([^ \]]+)\]$`)
	cvgEndProblem = "problem of %: cardinality"
)

// cvgKeptEnds takes out of the differences what one rule makes depend on the time before: where two links of records of one source want the single end of an object,
// the link that is in the KG already and stays holds it, and a build from nothing, which has none, takes the link with the smaller id (REQ-849; a decision keeps the
// rules of selection of an ingest without one, ADR-0123 decision 4 and ADR-0266 decision 6). It takes out a pair of links and the two problems that go with them only when all of that holds: the same
// type from the same object, one record each of one source, each record told as refused where the other is taken, and the kept link in the KG before the step.
func cvgKeptEnds(diff, before []string) []string {
	drop := map[int]bool{}
	problem := func(side, ref string) int {
		parts := strings.Split(ref, "/")
		want := side + " " + strings.Replace(cvgEndProblem, "%", parts[0]+"/"+parts[len(parts)-1], 1)
		return slices.Index(diff, want)
	}
	for i, k := range diff {
		km := cvgEndLink.FindStringSubmatch(k)
		if km == nil || km[1] != "- kept: " || !slices.ContainsFunc(before, func(l string) bool {
			return strings.HasPrefix(l, "link "+km[2]+" ") && strings.Contains(l, " -> "+km[4]+" ") && strings.Contains(l, km[5])
		}) {
			continue
		}
		for j, b := range diff {
			bm := cvgEndLink.FindStringSubmatch(b)
			if bm == nil || bm[1] != "+ built:" || drop[j] || bm[2] != km[2] || bm[3] != km[3] ||
				strings.SplitN(bm[5], "/", 2)[0] != strings.SplitN(km[5], "/", 2)[0] {
				continue
			}
			lost, taken := problem("- kept: ", bm[5]), problem("+ built:", km[5])
			if lost < 0 || taken < 0 {
				continue
			}
			drop[i], drop[j], drop[lost], drop[taken] = true, true, true, true
			break
		}
	}
	var out []string
	for i, l := range diff {
		if !drop[i] {
			out = append(out, l)
		}
	}
	return out
}

// [REQ-849]
// The order that found it: a server in one rack is merged into a server in another. The KG keeps the link it had.
func TestCvgAMergeKeepsTheLinkTheKGHasAtASingleEnd(t *testing.T) { cvgOrder(t, 19, 8) }

// [REQ-849]
// The differences an order of the comparison test found after a merge of a server in one rack into a server in another, and the ones that are still differences.
func TestCvgAKeptLinkOfOneSourceHoldsTheSingleEnd(t *testing.T) {
	const x = "{src_a/a-1 src_b/b-1 src_b/b-3}"
	diff := []string{
		`+ built: link MOUNTED_IN ` + x + ` -> {src_b/R1} "" grade=fact basis=declared refs=[src_b/ds_servers/b-1]`,
		`- kept:  link MOUNTED_IN ` + x + ` -> {src_b/R2} "" grade=fact basis=declared refs=[src_b/ds_servers/b-3]`,
		`- kept:  problem of src_b/b-1: cardinality`,
		`+ built: problem of src_b/b-3: cardinality`,
	}
	before := []string{`link MOUNTED_IN {src_a/a-1 src_b/b-3} -> {src_b/R2} "" grade=fact basis=declared refs=[src_b/ds_servers/b-3]`}
	if got := cvgKeptEnds(diff, before); len(got) != 0 {
		t.Errorf("a link that was there holds the end: %q", got)
	}
	if got := cvgKeptEnds(diff, nil); len(got) != len(diff) {
		t.Errorf("a link that was not there before holds nothing: %q", got)
	}
	if got := cvgKeptEnds(diff[:2], before); len(got) != 2 {
		t.Errorf("without the two problems the links are a difference: %q", got)
	}
	for _, extra := range []string{
		`- kept:  link MOUNTED_IN ` + x + ` -> {src_b/R1} "" grade=fact basis=declared refs=[src_b/ds_servers/b-1]`,
		`- kept:  problem of src_b/b-3: cardinality`,
	} {
		if got := cvgKeptEnds(append(slices.Clone(diff), extra), before); len(got) != 1 || got[0] != extra {
			t.Errorf("a second link or a second problem stays a difference: %q", got)
		}
	}
}
