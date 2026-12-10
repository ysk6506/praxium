package pgstorerig

import "testing"

func TestTheTestKGOfTheRigIsTheSameKGEveryTimeItIsAsked(t *testing.T) {
	a, b := SxKG(t, 1), SxKG(t, 1)
	if a != b || SxKG(t, 2) == a {
		t.Fatalf("%v and %v", a, b)
	}
}
