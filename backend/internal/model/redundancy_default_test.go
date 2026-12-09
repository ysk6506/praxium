package model_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The product gives a default min_alive by the kind of the group, and none where the number depends on the configuration.
// [REQ-432]
func TestAssumedMinAliveByKindOfGroup(t *testing.T) {
	r, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		group   string
		members int
		want    int
		ok      bool
	}{
		{"ot.ha_pair", 2, 1, true},
		{"ot.lag", 4, 1, true},
		{"ot.ecmp_group", 8, 1, true},
		{"ot.quorum_group", 3, 2, true},
		{"ot.quorum_group", 5, 3, true},
		{"ot.quorum_group", 4, 3, true},
		{"ot.quorum_group", 0, 0, false},
		{"ot.raid_group", 6, 0, false},
		{"ot.power_redundancy_group", 4, 0, false},
		{"ot.redundancy_group", 2, 0, false},
		{"ot.physical_server", 2, 0, false},
	} {
		got, ok := r.AssumedMinAlive(otID(c.group), c.members)
		if got != c.want || ok != c.ok {
			t.Errorf("%s with %d members = %d %v, want %d %v", c.group, c.members, got, ok, c.want, c.ok)
		}
	}
}
