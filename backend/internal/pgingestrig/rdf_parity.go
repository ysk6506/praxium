package pgingestrig

const RdfParitySource = `{"id":"src_rdf","name":"rdf","adapter":"file","datasets":[
 {"id":"ds_racks","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"rack_name"},{"name":"flag"},{"name":"note"}]},
 {"id":"ds_pods","parser":"csv","deletion":"none","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"rack_name"},{"name":"flag"},{"name":"note"}]}
]}`

const RdfParityMapping = `{"refinements":[
 {"id":"r_racks","input":"ds_racks","ops":[{"op":"filter","column":"flag","in":["on"]}]},
 {"id":"r_pods","input":"ds_pods","ops":[{"op":"filter","column":"flag","in":["on"]}]}],
"feeds":[
 {"id":"f_rack","dataset":"r_racks","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_name"},{"attribute":"asset_tag","column":"asset_id"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"asset_id"}],"priority":1}]},
 {"id":"f_pod","dataset":"r_pods","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_name"},{"attribute":"asset_tag","column":"asset_id"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"asset_id"}],"priority":1}]}
]}`
