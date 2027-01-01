package observe_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The questions of ADR-0243 C4 to C6, read by walking the links on a small synthetic world (all names are made up): the GPU from the
// server to the model version, the software chain from the service to the source, and what an agent may do where.

// [REQ-1555]
// The AI model and the endpoint are walked from a GPU, with the job and its owner.
func TestV2GpuEndToEndFromTheGpuToTheModelVersion(t *testing.T) {
	s := newSynth(t)
	srv := s.obj("PhysicalServer", "e2e-srv-01", nil, nil)
	gpu := s.obj("Accelerator", "e2e-srv-01-g0", nil, map[string]any{"accelerator_kind": "gpu", "gpu_uuid": "GPU-00000000-0000-4000-8000-0000000000c0"})
	node := s.obj("ClusterNode", "e2e-n01", nil, nil)
	sched := s.obj("Scheduler", "e2e-sched", nil, map[string]any{"scheduler_family": "kubernetes", "scheduler_kind": "kueue"})
	job := s.obj("Job", "serve-job", map[string]graph.ObjectID{"lt.managed_by": sched}, map[string]any{"job_kind": "service", "workload_purpose": "inference"})
	alloc := s.obj("Allocation", "serve-job-a0", map[string]graph.ObjectID{"lt.part_of": job}, map[string]any{"resource_kind": "gpu", "amount": int64(1)})
	who := s.obj("Team", "team-a", nil, nil)
	proj := s.obj("Project", "proj-e2e", nil, nil)
	svc := s.obj("ApplicationService", "chat-svc", nil, nil)
	model := s.obj("AiModel", "ref-model", nil, nil)
	ver := s.obj("AiModelVersion", "ref-model-1", map[string]graph.ObjectID{"lt.part_of": model}, map[string]any{"version": "1"})
	ep := s.obj("ModelEndpoint", "chat-ep", map[string]graph.ObjectID{"lt.part_of": svc}, map[string]any{"hosting": "internal"})
	run := s.obj("TrainingRun", "run-1", nil, map[string]any{"run_kind": "fine_tune"})
	tjob := s.obj("Job", "train-job", map[string]graph.ObjectID{"lt.managed_by": sched}, map[string]any{"job_kind": "batch", "workload_purpose": "fine_tuning"})
	s.link("PART_OF", gpu, srv)
	s.link("REALIZED_BY", node, srv)
	s.link("PART_OF", alloc, job)
	s.link("ALLOCATES", alloc, gpu)
	s.link("OWNED_BY", job, who)
	s.link("FOR_PROJECT", job, proj)
	s.link("FOR_SERVICE", job, svc)
	s.link("RUNS_ON", ep, job)
	s.link("SERVES", ep, ver)
	s.link("PART_OF", ver, model)
	s.link("USES_MODEL", svc, ep)
	s.link("PRODUCED_BY", ver, run)
	s.link("PART_OF", tjob, run)
	s.apply()

	s.want("the model version served on a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF", "<RUNS_ON", "SERVES"), "ref-model-1")
	s.want("the model of a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF", "<RUNS_ON", "SERVES", "PART_OF"), "ref-model")
	s.want("the GPUs behind a model version", s.walk(ver, "<SERVES", "RUNS_ON", "<PART_OF", "ALLOCATES"), "e2e-srv-01-g0")
	s.want("the server behind a model version", s.walk(ver, "<SERVES", "RUNS_ON", "<PART_OF", "ALLOCATES", "PART_OF"), "e2e-srv-01")
	s.want("the services that use the endpoint of a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF", "<RUNS_ON", "<USES_MODEL"), "chat-svc")
	s.want("the team of a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF", "OWNED_BY"), "team-a")
	s.want("the project of a GPU", s.walk(gpu, "<ALLOCATES", "PART_OF", "FOR_PROJECT"), "proj-e2e")
	s.want("the training job of a model version", s.walk(ver, "PRODUCED_BY", "<PART_OF"), "train-job")
	if got := s.attr(job, "workload_purpose"); got != "inference" {
		t.Errorf("the purpose of the job is %v, want inference", got)
	}
}

// [REQ-1554]
// From a service to the repository, the packages and the place it runs.
func TestV2SoftwareChainFromTheServiceToTheSource(t *testing.T) {
	s := newSynth(t)
	svc := s.obj("ApplicationService", "pay-svc", nil, nil)
	env := s.obj("Environment", "prod", nil, nil)
	wl := s.obj("Workload", "pay-wl", nil, nil)
	img := s.obj("ContainerImage", "pay-image", nil, map[string]any{"digest": "sha256:0000000000000000000000000000000000000000000000000000000000000001"})
	dep2 := s.obj("SoftwareDeployment", "pay-image-rollout", map[string]graph.ObjectID{"lt.deploys": img, "lt.runs_on": wl}, map[string]any{"deployment_kind": "kubernetes"})
	art := s.obj("BuildArtifact", "pay-artifact", nil, map[string]any{"artifact_kind": "container_image"})
	run := s.obj("BuildRun", "build-77", nil, map[string]any{"builder_id": "builder-1", "invocation_id": "77"})
	repo := s.obj("SourceRepository", "pay-repo", nil, map[string]any{"forge_kind": "gitea"})
	rev := s.obj("SourceRevision", "pay-rev", map[string]graph.ObjectID{"lt.part_of": repo}, map[string]any{"revision_kind": "commit", "commit_id": "0123456789abcdef"})
	pkg := s.obj("Package", "lib-x", nil, map[string]any{"ecosystem": "go", "package_name": "lib-x"})
	pv := s.obj("PackageVersion", "lib-x-1.0", nil, map[string]any{"version": "1.0"})
	dep := s.obj("SoftwareDeployment", "pay-rollout", map[string]graph.ObjectID{"lt.deploys": art, "lt.runs_on": wl}, map[string]any{"deployment_kind": "kubernetes"})
	s.link("REALIZED_BY", svc, dep)
	s.link("DEPLOYS", dep, art)
	s.link("RUNS_ON", dep, wl)
	s.link("PRODUCED_BY", art, run)
	s.link("BUILT_FROM", run, rev)
	s.link("PART_OF", rev, repo)
	s.link("DEPENDS_ON", art, pv)
	s.link("PART_OF", pv, pkg)
	s.link("MEMBER_OF", wl, env)
	s.link("DEPLOYS", dep2, img)
	s.link("RUNS_ON", dep2, wl)
	s.link("REALIZED_BY", svc, dep2)
	s.apply()

	s.want("the repository of a service", s.walk(svc, "REALIZED_BY", "DEPLOYS", "PRODUCED_BY", "BUILT_FROM", "PART_OF"), "pay-repo")
	s.want("the revision of a service", s.walk(svc, "REALIZED_BY", "DEPLOYS", "PRODUCED_BY", "BUILT_FROM"), "pay-rev")
	s.want("the packages of a service", s.walk(svc, "REALIZED_BY", "DEPLOYS", "DEPENDS_ON", "PART_OF"), "lib-x")
	s.want("the place of a service", s.walk(svc, "REALIZED_BY", "RUNS_ON"), "pay-wl", "pay-wl")
	s.want("the services that use a package version", s.walk(pv, "<DEPENDS_ON", "<DEPLOYS", "<REALIZED_BY"), "pay-svc")
	s.want("the services that run an image", s.walk(img, "<DEPLOYS", "<REALIZED_BY"), "pay-svc")
}

// [REQ-1555]
// An agent, its scope, its tools and the MCP server of a tool.
func TestV2AgentScopesTellWhatAnAgentMayDoWhere(t *testing.T) {
	s := newSynth(t)
	srv := s.obj("PhysicalServer", "agent-srv-01", nil, nil)
	ag := s.obj("Agent", "ops-agent", nil, map[string]any{"agent_kind": "assistant"})
	peer := s.obj("Agent", "peer-agent", nil, nil)
	scope := s.obj("AgentScope", "scope-1", map[string]graph.ObjectID{"lt.part_of": ag, "lt.applies_to": srv}, map[string]any{"task_kind": "diagnose", "permission_level": "read", "scope_detail": "read only"})
	mcp := s.obj("McpServer", "mcp-1", nil, map[string]any{"transport": "streamable_http"})
	tool := s.obj("McpTool", "restart-tool", map[string]graph.ObjectID{"lt.part_of": mcp}, map[string]any{"tool_name": "restart", "mutates": true, "reversibility": "reversible"})
	team := s.obj("Team", "ops-team", nil, nil)
	s.link("PART_OF", scope, ag)
	s.link("APPLIES_TO", scope, srv)
	s.link("PART_OF", tool, mcp)
	s.link("USES_TOOL", ag, tool)
	s.link("CALLS", ag, peer)
	s.link("OWNED_BY", ag, team)
	s.apply()

	s.want("where the agent may act", s.walk(ag, "<PART_OF", "APPLIES_TO"), "agent-srv-01")
	s.want("who may act on the server", s.walk(srv, "<APPLIES_TO", "PART_OF"), "ops-agent")
	s.want("the MCP server of an agent", s.walk(ag, "USES_TOOL", "PART_OF"), "mcp-1")
	s.want("the agents that call a peer", s.walk(peer, "<CALLS"), "ops-agent")
	if got := s.attr(scope, "permission_level"); got != "read" {
		t.Errorf("the permission level is %v, want read", got)
	}
}

// [REQ-1556]
// The planning flow of ADR-0243 C7 from the request to the allocation, in one walk: request, investment, allotment, order, arrived
// server, its GPU, the allocation and the job.
func TestV2PlanningFromTheDemandRequestToTheAllocation(t *testing.T) {
	s := newSynth(t)
	cycle := s.obj("PlanningCycle", "cycle-1", nil, map[string]any{"cycle_code": "c1", "capacity_stage": "demand_survey"})
	req := s.obj("DemandRequest", "req-001", nil, map[string]any{"purpose": "training", "resource_kind": "gpu", "quantity": int64(16), "owner_team": "team-a", "project_code": "proj-p", "capacity_stage": "demand_survey"})
	prod := s.obj("GpuProduct", "Reference accelerator", nil, map[string]any{"product_kind": "gpu", "manufacturer": "ACME", "product_name": "Reference accelerator", "part_number": "RA-1"})
	inv := s.obj("InvestmentCase", "inv-001", nil, map[string]any{"review_state": "approved", "amount": int64(1000), "currency": "XXX"})
	allot := s.obj("CapacityAllotment", "allot-001", nil, map[string]any{"resource_kind": "gpu", "quantity": int64(16), "state": "confirmed"})
	po := s.obj("PurchaseOrder", "po-001", nil, map[string]any{"quantity_ordered": int64(2), "state": "received"})
	proj := s.obj("Project", "proj-p", nil, nil)
	team := s.obj("Team", "team-a", nil, nil)
	srv := s.obj("PhysicalServer", "plan-srv-01", nil, nil)
	gpu := s.obj("Accelerator", "plan-srv-01-g0", nil, map[string]any{"accelerator_kind": "gpu", "gpu_uuid": "GPU-00000000-0000-4000-8000-0000000000d0"})
	sched := s.obj("Scheduler", "plan-sched", nil, map[string]any{"scheduler_family": "hpc_batch", "scheduler_kind": "slurm"})
	job := s.obj("Job", "plan-job", map[string]graph.ObjectID{"lt.managed_by": sched}, map[string]any{"job_kind": "batch", "project_code": "proj-p"})
	alloc := s.obj("Allocation", "plan-job-a0", map[string]graph.ObjectID{"lt.part_of": job}, map[string]any{"resource_kind": "gpu", "amount": int64(1)})
	limit := s.obj("UsageLimit", "plan-limit", map[string]graph.ObjectID{"lt.managed_by": sched, "lt.applies_to": proj}, map[string]any{"limit_kind": "quota"})
	s.link("PART_OF", req, cycle)
	s.link("OWNED_BY", req, team)
	s.link("FOR_PROJECT", req, proj)
	s.link("FOR_PRODUCT", req, prod)
	s.link("COVERED_BY", req, inv)
	s.link("FUNDED_BY", allot, inv)
	s.link("APPLIES_TO", allot, proj)
	s.link("FULFILLS", po, allot)
	s.link("FULFILLS", po, inv)
	s.link("FULFILLS", srv, po)
	s.link("PART_OF", gpu, srv)
	s.link("INSTANCE_OF", gpu, prod)
	s.link("PART_OF", alloc, job)
	s.link("ALLOCATES", alloc, gpu)
	s.link("FOR_PROJECT", job, proj)
	s.link("APPLIES_TO", limit, proj)
	s.link("ENFORCES", limit, allot)
	s.apply()

	s.want("the allotment that pays back a request", s.walk(req, "COVERED_BY", "<FUNDED_BY"), "allot-001")
	s.want("the servers that arrived for a request", s.walk(req, "COVERED_BY", "<FUNDED_BY", "<FULFILLS", "<FULFILLS"), "plan-srv-01")
	s.want("the GPUs that arrived for a request", s.walk(req, "COVERED_BY", "<FUNDED_BY", "<FULFILLS", "<FULFILLS", "<PART_OF"), "plan-srv-01-g0")
	s.want("the jobs on the GPUs of a request", s.walk(req, "COVERED_BY", "<FUNDED_BY", "<FULFILLS", "<FULFILLS", "<PART_OF", "<ALLOCATES", "PART_OF"), "plan-job")
	s.want("the jobs of the project of a request", sorted(s.walk(req, "FOR_PROJECT", "<FOR_PROJECT")), "plan-job", "req-001")
	s.want("the limit that holds an allotment", s.walk(allot, "<ENFORCES"), "plan-limit")
	s.want("the product of a request that a GPU is an instance of", s.walk(req, "FOR_PRODUCT", "<INSTANCE_OF"), "plan-srv-01-g0")
	// the standard model leaves the row scope to the organisation (ADR-0243): the properties a scope key would be made of are there
	for _, name := range []string{"Job", "Allocation", "UsageSummary", "DemandRequest"} {
		ot, _ := s.reg.ObjectTypeByName(name)
		for _, prop := range []string{"project_code", "service_name", "owner_team"} {
			if _, ok := s.propOf(ot.ID, prop); !ok && !(name == "DemandRequest" && prop == "project_code") {
				t.Errorf("%s has no property %s", name, prop)
			}
		}
		if got := len(s.reg.ScopeKeys(ot.ID)); got != 0 {
			t.Errorf("%s has %d scope keys, want none in the standard model", name, got)
		}
	}
}
