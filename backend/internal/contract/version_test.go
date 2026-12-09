package contract

import "testing"

// [REQ-262]
// The contract knows its version number, and an old name is taken for one major version and refused from the next.
func TestTheContractKnowsItsVersionAndAnOldNameLivesOneMajorVersion(t *testing.T) {
	v, err := CurrentVersion()
	if err != nil {
		t.Fatal(err)
	}
	if v.Major < 1 || v.String() == "" {
		t.Fatalf("the version of the contract: %+v", v)
	}
	for text, want := range map[string]Version{"1.0.0-alpha.1": {1, 0, 0, "alpha.1"}, "2.10.3": {2, 10, 3, ""}} {
		if got, err := ParseVersion(text); err != nil || got != want || got.String() != text {
			t.Errorf("%s: %+v %v", text, got, err)
		}
	}
	for _, bad := range []string{"", "1", "1.0", "1.0.x", "01.0.0", "1.0.0.0", "-1.0.0"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("%q was taken as a version", bad)
		}
	}
	for _, c := range []struct {
		introduced, current int
		accepted            bool
	}{{1, 1, true}, {1, 2, false}, {1, 3, false}, {2, 2, true}, {2, 1, false}, {2, 3, false}} {
		if AliasAccepted(c.introduced, c.current) != c.accepted {
			t.Errorf("an old name of major %d in major %d: want accepted=%v", c.introduced, c.current, c.accepted)
		}
	}
	if AliasEnd(1) != 2 {
		t.Errorf("an old name of major 1 ends at %d, want 2", AliasEnd(1))
	}
}
