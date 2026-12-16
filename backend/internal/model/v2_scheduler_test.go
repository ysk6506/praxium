package model_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The scheduler area of the second version (ADR-0243 C2): the HPC family and the Kubernetes family in one model, each read by
// walking the links from a GPU to the job, the person, the project and the service. Names are made up.

func TestV2SchedulerHpcFamilyFromGpuToJobAndOwner(t *testing.T) {
	s := newSynth(t)
	srv := s.obj("PhysicalServer", "hpc-srv-01", nil, nil)
	gpu := s.obj("Accelerator", "hpc-srv-01-g0", nil, map[string]any{"accelerator_kind": "gpu", "gpu_uuid": "GPU-00000000-0000-4000-8000-0000000000a0"})
	sched := s.obj("Scheduler", "hpc-1", nil, map[string]any{"scheduler_family": "hpc_batch", "scheduler_kind": "slurm"})
	queue := s.obj("Queue", "gpu-part", map[string]graph.ObjectID{"lt.part_of": sched}, map[string]any{"queue_kind": "partition"})
	pool := s.obj("CapacityPool", "gpu-nodes", map[string]graph.ObjectID{"lt.managed_by": sched}, map[string]any{"pool_kind": "node_set"})
	node := s.obj("SchedulerNode", "hpc-n01", map[string]graph.ObjectID{"lt.managed_by": sched}, map[string]any{"node_state": "mixed", "gpu_total": int64(8)})
	job := s.obj("Job", "j-1001", map[string]graph.ObjectID{"lt.managed_by": sched}, map[string]any{"job_kind": "batch", "job_state": "running", "workload_purpose": "training"})
	alloc := s.obj("Allocation", "j-1001-a0", map[string]graph.ObjectID{"lt.part_of": job}, map[string]any{"allocation_state": "active", "resource_kind": "gpu", "amount": int64(1)})
	who := s.obj("Person", "p-0001", nil, nil)
	proj := s.obj("Project", "proj-a", nil, nil)
	svc := s.obj("ApplicationService", "svc-a", nil, nil)
	limit := s.obj("UsageLimit", "q-1", map[string]graph.ObjectID{"lt.managed_by": sched, "lt.applies_to": queue}, map[string]any{"limit_kind": "quota", "resource_kind": "gpu", "amount": int64(64)})
	s.link("PART_OF", gpu, srv)
	s.link("REALIZED_BY", node, srv)
	s.link("MEMBER_OF", node, pool)
	s.link("MEMBER_OF", job, queue)
	s.link("PART_OF", alloc, job)
	s.link("PART_OF", queue, sched)
	s.link("ALLOCATES", alloc, gpu)
	s.link("ALLOCATES", alloc, node)
	s.link("OWNED_BY", job, who)
	s.link("FOR_PROJECT", job, proj)
	s.link("FOR_SERVICE", job, svc)
	s.link("APPLIES_TO", limit, queue)
	s.apply()

	s.want("the job that uses a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF"), "j-1001")
	s.want("the person of the job that uses a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF", "OWNED_BY"), "p-0001")
	s.want("the project of a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF", "FOR_PROJECT"), "proj-a")
	s.want("the service of a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF", "FOR_SERVICE"), "svc-a")
	s.want("the server of the node", s.walk(node, "REALIZED_BY"), "hpc-srv-01")
	s.want("the jobs of the nodes of the pool", s.walk(pool, "<MEMBER_OF", "<ALLOCATES", "PART_OF"), "j-1001")
	s.want("the limits of a queue", s.walk(queue, "<APPLIES_TO"), "q-1")
	s.want("the queue of a job", s.walk(job, "MEMBER_OF", "PART_OF"), "hpc-1")
}

func TestV2SchedulerKubernetesFamilyUsesTheClusterNodeAndTheObjectUid(t *testing.T) {
	s := newSynth(t)
	srv := s.obj("PhysicalServer", "k8s-srv-01", nil, nil)
	gpu := s.obj("Accelerator", "k8s-srv-01-g0", nil, map[string]any{"accelerator_kind": "gpu", "gpu_uuid": "GPU-00000000-0000-4000-8000-0000000000b0"})
	node := s.obj("ClusterNode", "k8s-n01", nil, nil)
	sched := s.obj("Scheduler", "kq-1", nil, map[string]any{"scheduler_family": "kubernetes", "scheduler_kind": "kueue"})
	// A Kubernetes job has no scheduler-side number: its object UID is the key.
	job := s.obj("Job", "train-job", nil, map[string]any{"job_kind": "batch", "workload_purpose": "training"})
	alloc := s.obj("Allocation", "train-job-a0", map[string]graph.ObjectID{"lt.part_of": job}, map[string]any{"resource_kind": "gpu", "amount": int64(8)})
	wl := s.obj("Workload", "train-wl", nil, nil)
	s.link("PART_OF", gpu, srv)
	s.link("REALIZED_BY", node, srv)
	s.link("MANAGED_BY", node, sched)
	s.link("MANAGED_BY", job, sched)
	s.link("REALIZED_BY", job, wl)
	s.link("PART_OF", alloc, job)
	s.link("ALLOCATES", alloc, gpu)
	s.link("ALLOCATES", alloc, node)
	s.apply()

	s.want("the job of a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF"), "train-job")
	s.want("the workload of a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF", "REALIZED_BY"), "train-wl")
	s.want("the jobs of a cluster node", s.walk(node, "<ALLOCATES", "PART_OF"), "train-job")
	s.want("the scheduler of a node", s.walk(node, "MANAGED_BY"), "kq-1")
}

func TestV2SchedulerObjectsThatEndAreEphemeralAndTheRestAreNot(t *testing.T) {
	s := newSynth(t)
	for name, want := range map[string]string{"Job": "ephemeral", "Allocation": "ephemeral", "Scheduler": "", "UsageSummary": "", "Queue": ""} {
		ot, ok := s.reg.ObjectTypeByName(name)
		if !ok {
			t.Fatalf("no object type %s", name)
		}
		if ot.RetentionClass != want {
			t.Errorf("%s: retention class %q, want %q", name, ot.RetentionClass, want)
		}
	}
}

// A small, fast load: the number of links a burst of jobs writes, and that the answers stay right. The big measurement belongs to a
// real environment (ADR-0243 C2, point 4).
func TestV2SchedulerBurstOfJobsWritesTheLinksItShould(t *testing.T) {
	const jobs, gpusPerJob = 200, 4
	s := newSynth(t)
	srv := s.obj("PhysicalServer", "load-srv", nil, nil)
	sched := s.obj("Scheduler", "load-1", nil, map[string]any{"scheduler_family": "hpc_batch", "scheduler_kind": "slurm"})
	queue := s.obj("Queue", "load-q", map[string]graph.ObjectID{"lt.part_of": sched}, map[string]any{"queue_kind": "partition"})
	gpus := make([]graph.ObjectID, gpusPerJob)
	for g := range gpus {
		gpus[g] = s.obj("Accelerator", fmt.Sprintf("load-g%d", g), nil, map[string]any{"accelerator_kind": "gpu", "gpu_uuid": fmt.Sprintf("GPU-00000000-0000-4000-8000-%012d", g)})
		s.link("PART_OF", gpus[g], srv)
	}
	s.apply()
	start := time.Now()
	links := 0
	for j := 0; j < jobs; j++ {
		job := s.obj("Job", fmt.Sprintf("j-%04d", j), map[string]graph.ObjectID{"lt.managed_by": sched}, map[string]any{"job_kind": "batch"})
		alloc := s.obj("Allocation", fmt.Sprintf("j-%04d-a0", j), map[string]graph.ObjectID{"lt.part_of": job}, map[string]any{"resource_kind": "gpu", "amount": int64(gpusPerJob)})
		s.link("MEMBER_OF", job, queue)
		s.link("PART_OF", alloc, job)
		links += 2
		for _, g := range gpus {
			s.link("ALLOCATES", alloc, g)
			links++
		}
	}
	s.apply()
	if took := time.Since(start); took > 60*time.Second {
		t.Errorf("%d jobs with %d links took %v", jobs, links, took)
	}
	if got := len(s.walk(queue, "<MEMBER_OF")); got != jobs {
		t.Errorf("the queue has %d jobs, want %d", got, jobs)
	}
	if got := len(s.walk(gpus[0], "<ALLOCATES")); got != jobs {
		t.Errorf("a GPU has %d allocations, want %d", got, jobs)
	}
}
