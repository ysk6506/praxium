package pgingestmake

import (
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"strings"
)

// rclTagIdentity is the mapping of the first source with a rack that is known by its tag, so that two records of one tag are one object.
func rclTagIdentity() string {
	m := strings.Replace(pgingestrig.RclMappingA, `{"attribute":"asset_tag","column":"rack_id"}`, `{"attribute":"asset_tag","column":"tag"}`, 1)
	return strings.Replace(m, `{"property":"asset_tag","column":"rack_id"}`, `{"property":"asset_tag","column":"tag"}`, 1)
}
