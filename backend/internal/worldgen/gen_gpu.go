package worldgen

// The GPUs of a site and the scheduler that places jobs on them (ADR-0243): a scheduler with a queue, and for each GPU server four GPUs,
// the node the scheduler knows it by, a job on the queue and the allocation that gives the job the GPUs. Nothing is made unless the
// parameter gpu_servers is above zero, so the worlds made before it are the same.
const gpusPerServer = 4

func (g *gen) gpuEstate(c *siteCtx) {
	if g.p.GpuServers == 0 {
		return
	}
	s := c.s
	sched := g.obj(tScheduler, mkid("sched", s)).set(kS("name", "sched-"+itoa(s)), kS("scheduler_family", "hpc_batch"), kS("scheduler_kind", "slurm"),
		kS("cluster_name", "gpu-"+itoa(s))).emit()
	queue := g.obj(tQueue, mkid("queue", s)).set(kS("name", "gpu-part-"+itoa(s)), kS("queue_kind", "partition")).in(lPartOf, sched).emit()
	for i := 0; i < g.p.GpuServers && g.err == nil; i++ {
		srv := g.obj(tServer, mkid("gsrv", s, i)).set(kS("name", "gsrv-"+itoa(s)+"-"+itoa(i)), kS("manufacturer", pickOf(serverMakers, hash64(mkid("gsrv", s, i))))).emit()
		node := g.obj(tSchedNode, child(srv.id, "node", 0)).set(kS("name", "gnode-"+itoa(s)+"-"+itoa(i))).in(lManagedBy, sched).emit()
		g.link(lRealizedBy, node, srv)
		job := g.obj(tJob, mkid("job", s, i)).set(kS("name", "job-"+itoa(s)+"-"+itoa(i)), kS("job_number", itoa(1000+i)), kS("job_kind", "batch"),
			kS("workload_purpose", "training")).in(lManagedBy, sched).emit()
		g.link(lMemberOf, job, queue)
		alloc := g.obj(tAllocation, child(job.id, "alloc", 0)).set(kS("name", "alloc-"+itoa(s)+"-"+itoa(i)), kS("resource_set", node.id+":gpu"),
			kS("resource_kind", "gpu")).in(lPartOf, job).emit()
		for j := 0; j < gpusPerServer; j++ {
			gpu := g.obj(tAccelerator, child(srv.id, "gpu", j)).set(kS("accelerator_kind", "gpu")).in(lPartOf, srv).emit()
			g.link(lAllocates, alloc, gpu)
		}
	}
}
