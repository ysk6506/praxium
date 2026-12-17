package main

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

// [REQ-1915]
// The section compat of the server numbers is the report of `praxium version --compat --json`: the same formats, numbers, standard model hash and one line
// per release, because one function makes both.
func TestWfbTheCompatSectionOfTheServerNumbersIsTheReportOfTheVersionCommand(t *testing.T) {
	d := modelWiring(t)
	var out, errOut bytes.Buffer
	var rep compatReport
	if code := execute([]string{"version", "--compat", "--json"}, &out, &errOut, d); code != exitOK || json.Unmarshal(out.Bytes(), &rep) != nil {
		t.Fatalf("version --compat --json: %d %s%s", code, out.String(), errOut.String())
	}
	n, err := serverInfoFor("memory", nil).Numbers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(n.Compat.Formats, rep.Formats) || !reflect.DeepEqual(n.Compat.Numbers, rep.Numbers) || n.Compat.StandardModelHash != rep.Standard {
		t.Fatalf("the numbers differ: server %+v, command %+v", n.Compat, rep)
	}
	if len(rep.Releases) == 0 || len(n.Compat.Releases) != len(rep.Releases) {
		t.Fatalf("the releases: server %d, command %d", len(n.Compat.Releases), len(rep.Releases))
	}
	for i, l := range rep.Releases {
		got := n.Compat.Releases[i]
		if got.Version != l.Version || got.Back != l.Back || !reflect.DeepEqual(got.Raised, l.Raised) || !reflect.DeepEqual(got.Changed, l.Changed) {
			t.Errorf("release %d: server %+v, command %+v", i, got, l)
		}
	}
}
