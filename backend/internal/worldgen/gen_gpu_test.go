package worldgen

import "testing"

// The GPU estate of a site (ADR-0243) is made only when asked, and every object and link of it is allowed by the standard model.
func TestGpuEstateIsMadeOnlyWhenAsked(t *testing.T) {
	plain, _ := runAll(t, smallWorld(t, 1, 3000, nil))
	if n := plain.Counts.ObjectsByType["Scheduler"]; n != 0 {
		t.Fatalf("a world with no gpu_servers has %d schedulers", n)
	}
	w := smallWorld(t, 1, 3000, func(p *Params) { p.GpuServers = 2 })
	m, _ := runAll(t, w)
	sites := int64(w.P.Sites)
	for name, per := range map[string]int64{"Scheduler": 1, "Queue": 1, "SchedulerNode": 2, "Job": 2, "Allocation": 2, "Accelerator": 2 * gpusPerServer} {
		if got := m.Counts.ObjectsByType[name]; got != per*sites {
			t.Errorf("%s: %d, want %d", name, got, per*sites)
		}
	}
	if got := m.Counts.LinksByType["ALLOCATES"]; got != 2*gpusPerServer*sites {
		t.Errorf("ALLOCATES: %d, want %d", got, 2*gpusPerServer*sites)
	}
}
