package pgschema

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the records of the releases (ADR-0164). Their names start with dgr so that they never meet a name of the other tests of
// this unit; they declare no method.

// [REQ-814]
// The standard model only adds from release to release: the standard model of this build is an addition to the standard model of every
// release whose record the build holds (pgschema.Diff from each adds and takes nothing away). A change that takes something away fails
// here, and the records are named by their versions and carry the hash of their standard model.
func TestDgrTheStandardModelIsAnAdditionToTheOneOfEveryRelease(t *testing.T) {
	releases, err := Releases()
	if err != nil || len(releases) == 0 {
		t.Fatalf("the records of the releases: %d %v", len(releases), err)
	}
	now, err := StandardManifest()
	if err != nil {
		t.Fatalf("the standard model of this build: %v", err)
	}
	if err := AdditiveSince(releases, now); err != nil {
		t.Fatalf("the standard model of this build is not an addition: %v", err)
	}
	for _, r := range releases {
		if _, err := r.StandardHash(); err != nil || r.Formats["generator"] == 0 {
			t.Errorf("the record of %s: %v %v", r.Version, err, r.Formats)
		}
	}
	if releases[0].Version != "0" {
		t.Errorf("the first record is %q, want the record 0 made before the first release that kept one", releases[0].Version)
	}

	less := now
	less.Types = slices.Clone(now.Types)
	less.Types[0].Docs = less.Types[0].Docs[:len(less.Types[0].Docs)-1]
	err = AdditiveSince([]Release{{Version: "9.9.9", Standard: now}}, less)
	if kernel.CodeOf(err) != CodeNotAdditive || !strings.Contains(err.Error(), "9.9.9") {
		t.Fatalf("a model that takes an attribute away from a release: %v", err)
	}
	fewer := now
	fewer.Types = now.Types[1:]
	if AdditiveSince([]Release{{Version: "1", Standard: now}}, fewer) == nil {
		t.Fatal("a model that takes a type away from a release is an addition")
	}
}

// [REQ-814]
// A record that cannot be read refuses the list of the records, and the versions are ordered by the rules of the semantic versioning.
func TestDgrARecordThatCannotBeReadIsRefusedAndTheVersionsAreOrdered(t *testing.T) {
	good := `{"version":"%s","formats":{"generator":1},"standard":{"registry_hash":"` + strings.Repeat("ab", 32) + `","types":[{"type_no":1,"docs":[]}]}}`
	rec := func(v string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(strings.Replace(good, "%s", v, 1))}
	}
	got, err := readReleases(fstest.MapFS{"r/0.2.0.json": rec("0.2.0"), "r/0.json": rec("0"), "r/0.10.0-alpha.1.json": rec("0.10.0-alpha.1")}, "r")
	if err != nil || len(got) != 3 || got[0].Version != "0" || got[1].Version != "0.2.0" || got[2].Version != "0.10.0-alpha.1" {
		t.Fatalf("the records in order: %+v %v", got, err)
	}
	for name, fs := range map[string]fstest.MapFS{
		"not JSON":            {"r/1.json": {Data: []byte("{")}},
		"named by another":    {"r/2.json": rec("1")},
		"no hash":             {"r/1.json": {Data: []byte(`{"version":"1","standard":{"types":[{"type_no":1}]}}`)}},
		"a hash that is none": {"r/1.json": {Data: []byte(`{"version":"1","standard":{"registry_hash":"x","types":[{"type_no":1}]}}`)}},
		"no types":            {"r/1.json": {Data: []byte(`{"version":"1","standard":{"registry_hash":"` + strings.Repeat("ab", 32) + `"}}`)}},
		"a path in the name":  {"r/1.json": {Data: []byte(`{"version":"a/b","standard":{"registry_hash":"` + strings.Repeat("ab", 32) + `","types":[{"type_no":1}]}}`)}},
		"no folder":           {},
		"a folder in it":      {"r/sub/1.json": rec("1")},
	} {
		if _, err := readReleases(fs, "r"); kernel.CodeOf(err) != CodeReleaseInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0", "0.0.0", 0}, {"0.1.0", "0.2.0", -1}, {"0.10.0", "0.9.0", 1}, {"1.0.0-alpha.1", "1.0.0", -1}, {"1.0.0", "1.0.0-rc.1", 1},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", -1}, {"1.0.0-alpha", "1.0.0-alpha.1", -1}, {"1.0.0-alpha.1", "1.0.0-alpha", 1},
		{"1.0.0-alpha.1", "1.0.0-beta", -1}, {"1.0.0-1", "1.0.0-alpha", -1}, {"1.0.0-alpha", "1.0.0-1", 1}, {"1.0.0-rc.1", "1.0.0-rc.1", 0},
	} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}
