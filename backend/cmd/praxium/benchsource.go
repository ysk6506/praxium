package main

import (
	"context"
	"fmt"
	"iter"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// benchSource is the synthetic source: racks, and servers that are mounted in them. The servers are read after a cursor, the racks whole.
const benchSourceJSON = `{"id":"src_bench","name":"bench","adapter":"http","connection":{"base_url":"https://bench.example.test/v1","auth":{"kind":"none"}},"datasets":[
 {"id":"ds_racks","request":{"path":"/racks"},"records_path":"items","natural_key":["rack_id"],
  "columns":[{"name":"rack_id"},{"name":"name"},{"name":"tag"}]},
 {"id":"ds_servers","receive_mode":"incremental","incremental":{"cursor":"changed","param":"changed_since"},"request":{"path":"/servers"},"records_path":"items",
  "natural_key":["asset_id"],
  "columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"name"},{"name":"rack_tag"},{"name":"changed"}]}]}`

const benchMappingJSON = `{"id":"map_bench","feeds":[
 {"id":"f_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"name"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"components":[{"property":"asset_tag","column":"tag"}],"priority":1}]},
 {"id":"f_server","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"name"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}],
"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["rack_tag"]},"to":{"feed":"f_rack","columns":["tag"]},"condition":"same_key","basis":"declared"}]}`

// benchWorld is the synthetic source's records, made when a page is asked for and kept nowhere: the reader holds a page at a time, as the
// pipeline does, so that what the command measures is the pipeline's memory and not the generator's.
type benchWorld struct {
	racks, servers, stride int
	// changed says that the servers whose number is a multiple of stride have changed since the first run.
	mu      sync.Mutex
	changed bool
}

var (
	benchEarly = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	benchLate  = time.Date(2030, 6, 1, 0, 0, 0, 0, time.UTC)
)

func (b *benchWorld) change() { b.mu.Lock(); b.changed = true; b.mu.Unlock() }

func (b *benchWorld) isChanged() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.changed }

func benchRack(i int) map[string]any {
	return map[string]any{"rack_id": fmt.Sprintf("RK%09d", i), "name": fmt.Sprintf("rack-%09d", i), "tag": fmt.Sprintf("RT%09d", i)}
}

// server is the record of server i; v2 says it is read after it changed.
func (b *benchWorld) server(i int, v2 bool) map[string]any {
	name := fmt.Sprintf("server-%09d", i)
	if v2 {
		name += "-v2"
	}
	at := serverTime(i, v2)
	return map[string]any{"asset_id": fmt.Sprintf("SV%09d", i), "serial": fmt.Sprintf("SN%09d", i), "manufacturer": "Zorvane", "name": name,
		"rack_tag": fmt.Sprintf("RT%09d", i%b.racks), "changed": at.Format(time.RFC3339)}
}

// ReadPages gives the records of a dataset, after the cursor when it is asked to.
func (b *benchWorld) ReadPages(ctx context.Context, _ string, ds ingest.Dataset, opts ingest.PageOptions) iter.Seq2[ingest.Page, error] {
	return func(yield func(ingest.Page, error) bool) {
		rb, err := ingest.NewRowBuilder(ds)
		if err != nil {
			yield(ingest.Page{}, err)
			return
		}
		w := ingest.NewPageWriter(ds, opts)
		line := 0
		add := func(rec map[string]any) bool {
			line++
			return w.Add(ctx, rb.Record(rec, line, ""), nil, yield)
		}
		switch ds.ID {
		case "ds_racks":
			for i := 0; i < b.racks; i++ {
				if !add(benchRack(i)) {
					return
				}
			}
		default:
			if !b.servers2(ctx, opts.Since, add) {
				return
			}
		}
		w.Finish(yield, ingest.Completeness{Complete: true})
	}
}

// servers2 gives the servers after the cursor: all of them, or after the first run only the ones that changed, as a source with an index on
// the cursor gives them (the time to find them is not the pipeline's).
func (b *benchWorld) servers2(ctx context.Context, since string, add func(map[string]any) bool) bool {
	changed := b.isChanged()
	after, _ := time.Parse(time.RFC3339Nano, since)
	for i := 0; i < b.servers; i++ {
		if ctx.Err() != nil {
			return false
		}
		v2 := changed && i%b.stride == 0
		if since != "" && !serverTime(i, v2).After(after) {
			continue
		}
		if !add(b.server(i, v2)) {
			return false
		}
	}
	return true
}

// serverTime is the cursor of server i: the time of its record, which is later once it changed.
func serverTime(i int, v2 bool) time.Time {
	if v2 {
		return benchLate.Add(time.Duration(i/1000) * time.Second)
	}
	return benchEarly.Add(time.Duration(i/1000) * time.Second)
}

func (b *benchWorld) Check(ctx context.Context, source string, ds ingest.Dataset) ingest.CheckResult {
	return ingest.CheckFirstPage(ctx, b, source, ds)
}
