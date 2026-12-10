package pgingestrig

import (
	"strings"
)

// rcpVolatileMapping is the mapping of the tests of the expansion with a feed that only attaches the power state, which is volatile, to
// the servers (it makes no object), so a cell it cannot read is a problem of the computation and not of the receiving.
func RcpVolatileMapping(t TB) string {
	t.Helper()
	m := PgiMappingJSON
	feed := ` {"id":"f_state","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":false,"basis":"observed",
  "attributes":[{"attribute":"power_state","column":"power_state"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]},
`
	m = strings.Replace(m, ` {"id":"f_vm"`, feed+` {"id":"f_vm"`, 1)
	if !strings.Contains(m, "f_state") || strings.Count(m, "power_state") != 2 {
		t.Fatal("the mapping of the test was not made")
	}
	return m
}
