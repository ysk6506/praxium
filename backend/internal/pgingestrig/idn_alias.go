package pgingestrig

const IdnServerSource = `{"id":"src_idn","name":"idn","adapter":"file","datasets":[
 {"id":"ds_s","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"uuid"}]}]}`

const IdnServerMapping = `{"feeds":[
 {"id":"f_s","dataset":"ds_s","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1},
              {"components":[{"property":"system_uuid","column":"uuid"}],"priority":2}]}]}`

func IdnServers(rows ...string) PgiTexts {
	return PgiTexts{"ds_s": "asset_id,serial,manufacturer,uuid\n" + IdnJoin(rows...)}
}
