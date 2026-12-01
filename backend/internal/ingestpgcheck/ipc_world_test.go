package ingestpgcheck

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/worldgen"
)

// The example definitions of `praxium ingest init` (the same documents as ingestcheck/testdata and pgcheck/testdata) and the files the
// old acceptance checks made of a generated world for them: racks and servers (CSV), hosts and virtual machines (JSON Lines) and a power
// report (CSV) that gives a second value for the virtual machines.

//go:embed testdata/source.json
var ipcSourceJSON string

//go:embed testdata/mapping.json
var ipcMappingJSON string

// ipcFiles are the files of the datasets, by dataset.
type ipcFiles map[string]string

// ipcWorld makes the files and the truth of a generated world. clean leaves the flaws out, so that the files carry every row.
func ipcWorld(t testing.TB, reg *model.Registry, seed uint64, scale int64, clean bool) (ipcFiles, []byte) {
	t.Helper()
	p := worldgen.DefaultParams(seed, scale)
	if clean {
		p.Imperfections = worldgen.Imperfections{}
	}
	w, err := worldgen.Build(reg, p)
	if err != nil {
		t.Fatal(err)
	}
	st := worldgen.NewMemStore()
	if _, err := w.Run(st, worldgen.RunOptions{Truth: true, Views: true}); err != nil {
		t.Fatal(err)
	}
	truth := st.Files[worldgen.TruthFile].Bytes()
	return ipcFiles{
		"ds_racks":    st.Files["racks.csv"].String(),
		"ds_servers":  st.Files["servers.csv"].String(),
		"ds_hosts":    ipcLines(t, st, "virt/hosts-"),
		"ds_vms":      ipcLines(t, st, "virt/vms-"),
		"ds_vm_power": ipcPower(truth),
	}, truth
}

// ipcLines turns the JSON pages of the virtualization view into one line per item, in the order of the pages.
func ipcLines(t testing.TB, st *worldgen.MemStore, prefix string) string {
	t.Helper()
	var names []string
	for n := range st.Files {
		if strings.HasPrefix(n, prefix) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var out strings.Builder
	for _, n := range names {
		var page struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(st.Files[n].Bytes(), &page); err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		for _, it := range page.Items {
			out.Write(it)
			out.WriteByte('\n')
		}
	}
	return out.String()
}

// ipcPower is a second export that names the same virtual machines by their instance uuid.
func ipcPower(truth []byte) string {
	var out strings.Builder
	out.WriteString("instance_uuid,power_state\n")
	for _, line := range bytes.Split(truth, []byte("\n")) {
		var rec struct {
			Type  string            `json:"type"`
			Props map[string]any    `json:"props"`
			Ids   map[string]string `json:"identifiers"`
		}
		if json.Unmarshal(line, &rec) != nil || rec.Type != "ot.virtual_machine" {
			continue
		}
		if id, ok := rec.Ids["is.vm_instance_uuid"]; ok {
			fmt.Fprintf(&out, "%s,%v\n", id, rec.Props["power_state"])
		}
	}
	return out.String()
}

// with is the files with one replaced.
func (f ipcFiles) with(ds, text string) ipcFiles {
	out := ipcFiles{}
	for k, v := range f {
		out[k] = v
	}
	out[ds] = text
	return out
}
