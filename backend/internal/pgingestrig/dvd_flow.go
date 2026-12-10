package pgingestrig

import (
	"fmt"
	"strings"
)

const DvfDerivedSource = `{"id":"src_dvf","name":"dvf","adapter":"file","datasets":[
 {"id":"ds_a","parser":"csv","natural_key":["id"],"columns":[{"name":"id"},{"name":"tags"}]}]}`

const DvfDerivedMapping = `{"refinements":[{"id":"r_exp","input":"ds_a","ops":[{"op":"expand_rows","column":"tags","separator":";","into":["tag"]}]}],
 "feeds":[{"id":"f_rack","dataset":"r_exp","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"id"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"tag"}],"priority":1}]}]}`

func DvfText(lines [][2]string) string {
	var b strings.Builder
	b.WriteString("id,tags\n")
	for _, l := range lines {
		fmt.Fprintf(&b, "%s,%s\n", l[0], l[1])
	}
	return b.String()
}
