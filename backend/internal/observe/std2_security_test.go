package observe_test

import (
	"sort"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The security policy area of the second version (ADR-0243 9th step): a device rulebase, a cloud security group and a Kubernetes network
// policy in one model. Two questions are answered by walking the links: which rule lets service A talk to service B, and which rules lose
// their target when a server is taken away. Every name is made up.

type secWorld struct {
	*synth
	fw, zin, zout                    graph.ObjectID
	svcA, svcB, svcC                 graph.ObjectID
	vmA, vmB, vmC                    graph.ObjectID
	ipA, ipB, ipC                    graph.ObjectID
	allowAB, dropAC, k8sRule, sgRule graph.ObjectID
}

func vmWithIP(s *synth, vrf graph.ObjectID, name, ip string) (vm, addr graph.ObjectID) {
	vm = s.obj("VirtualMachine", name, nil, nil)
	nic := s.obj("VirtualNic", name+"-nic", map[string]graph.ObjectID{"lt.part_of": vm}, map[string]any{"device_index": int64(0)})
	pfx := s.obj("Prefix", "pfx-"+name, map[string]graph.ObjectID{"lt.part_of": vrf}, nil)
	s.link("PART_OF", pfx, vrf)
	addr = s.obj("IpAddress", ip, map[string]graph.ObjectID{"lt.part_of": pfx}, nil)
	s.link("PART_OF", nic, vm)
	s.link("ASSIGNED_TO", addr, nic)
	s.link("PART_OF", addr, pfx)
	return vm, addr
}

func newSecWorld(t *testing.T) *secWorld {
	s := newSynth(t)
	w := &secWorld{synth: s}
	w.fw = s.obj("Firewall", "fw-1", nil, nil)
	w.zin = s.obj("SecurityZone", "zone-in", map[string]graph.ObjectID{"lt.part_of": w.fw}, map[string]any{"zone_kind": "internal"})
	w.zout = s.obj("SecurityZone", "zone-out", map[string]graph.ObjectID{"lt.part_of": w.fw}, map[string]any{"zone_kind": "dmz"})
	vrf := s.obj("NetworkInstance", "vrf-1", nil, map[string]any{"instance_type": "l3_vrf"})
	w.vmA, w.ipA = vmWithIP(s, vrf, "vm-a", "192.0.2.10")
	w.vmB, w.ipB = vmWithIP(s, vrf, "vm-b", "192.0.2.20")
	w.vmC, w.ipC = vmWithIP(s, vrf, "vm-c", "192.0.2.30")
	w.svcA = s.obj("ApplicationService", "svc-a", nil, nil)
	w.svcB = s.obj("ApplicationService", "svc-b", nil, nil)
	w.svcC = s.obj("ApplicationService", "svc-c", nil, nil)
	s.link("REALIZED_BY", w.svcA, w.vmA)
	s.link("REALIZED_BY", w.svcB, w.vmB)
	s.link("REALIZED_BY", w.svcC, w.vmC)
	// the device rulebase: an allow rule from the address of A to a group that holds the address of B, and a drop rule from A to C
	pol := s.obj("SecurityPolicy", "fw-1-rules", map[string]graph.ObjectID{"lt.part_of": w.fw}, map[string]any{"policy_kind": "device_rulebase", "evaluation_mode": "ordered_first_match"})
	objA := s.obj("AddressObject", "obj-a", map[string]graph.ObjectID{"lt.part_of": w.fw}, map[string]any{"address_kind": "host", "value": "192.0.2.10"})
	objB := s.obj("AddressObject", "obj-b", map[string]graph.ObjectID{"lt.part_of": w.fw}, map[string]any{"address_kind": "host", "value": "192.0.2.20"})
	grp := s.obj("AddressGroup", "grp-b", map[string]graph.ObjectID{}, nil)
	https := s.obj("ServiceObject", "svc-https", map[string]graph.ObjectID{"lt.part_of": w.fw}, map[string]any{"protocol": "tcp", "destination_ports": "443"})
	w.allowAB = s.obj("SecurityRule", "rule-allow-ab", map[string]graph.ObjectID{"lt.part_of": pol}, map[string]any{"position": int64(1), "action": "accept", "direction": "ingress", "enabled": true})
	w.dropAC = s.obj("SecurityRule", "rule-drop-ac", map[string]graph.ObjectID{"lt.part_of": pol}, map[string]any{"position": int64(2), "action": "drop", "enabled": true})
	s.link("PART_OF", w.allowAB, pol)
	s.link("PART_OF", w.dropAC, pol)
	s.link("RESOLVES_TO", objA, w.ipA)
	s.link("RESOLVES_TO", objB, w.ipB)
	s.link("MEMBER_OF", objB, grp)
	s.link("MATCHES_SOURCE", w.allowAB, objA)
	s.link("MATCHES_DESTINATION", w.allowAB, grp)
	s.link("MATCHES_SERVICE", w.allowAB, https)
	s.link("FROM_ZONE", w.allowAB, w.zin)
	s.link("TO_ZONE", w.allowAB, w.zout)
	s.link("MATCHES_SOURCE", w.dropAC, w.ipA)
	s.link("MATCHES_DESTINATION", w.dropAC, w.ipC)
	// a Kubernetes network policy: the workload of A may reach the workload of B
	wlA := s.obj("Workload", "wl-a", map[string]graph.ObjectID{"lt.part_of": s.obj("Namespace", "ns-1", map[string]graph.ObjectID{"lt.part_of": s.obj("ContainerCluster", "k8s-1", nil, nil)}, nil)}, map[string]any{"workload_kind": "deployment"})
	wlB := s.obj("Workload", "wl-b", map[string]graph.ObjectID{"lt.part_of": s.ids["ns-1"]}, map[string]any{"workload_kind": "deployment"})
	kp := s.obj("SecurityPolicy", "np-b", nil, map[string]any{"policy_kind": "kubernetes_network_policy", "evaluation_mode": "additive_allow"})
	w.k8sRule = s.obj("SecurityRule", "np-b-r1", map[string]graph.ObjectID{"lt.part_of": kp}, map[string]any{"action": "accept", "direction": "ingress"})
	s.link("PART_OF", w.k8sRule, kp)
	s.link("APPLIES_TO", kp, wlB)
	s.link("MATCHES_SOURCE", w.k8sRule, wlA)
	s.link("MATCHES_DESTINATION", w.k8sRule, wlB)
	svcK := s.obj("ApplicationService", "svc-k-a", nil, nil)
	svcL := s.obj("ApplicationService", "svc-k-b", nil, nil)
	s.link("REALIZED_BY", svcK, wlA)
	s.link("REALIZED_BY", svcL, wlB)
	// a cloud security group of B that lets the group of A in
	sgA := s.obj("SecurityPolicy", "sg-a", nil, map[string]any{"policy_kind": "cloud_security_group", "evaluation_mode": "additive_allow"})
	sgB := s.obj("SecurityPolicy", "sg-b", nil, map[string]any{"policy_kind": "cloud_security_group", "evaluation_mode": "additive_allow"})
	w.sgRule = s.obj("SecurityRule", "sg-b-r1", map[string]graph.ObjectID{"lt.part_of": sgB}, map[string]any{"action": "accept", "direction": "ingress", "protocol": "tcp", "destination_ports": "5432"})
	s.link("PART_OF", w.sgRule, sgB)
	s.link("APPLIES_TO", sgA, w.vmA)
	s.link("APPLIES_TO", sgB, w.vmB)
	s.link("MATCHES_SOURCE", w.sgRule, sgA)
	return w.apply2()
}

func (w *secWorld) apply2() *secWorld { w.apply(); return w }

func set(names []string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

func union(parts ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range parts {
		for _, n := range p {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	sort.Strings(out)
	return out
}

// endpoints are what a rule can name for a service: the hosts that realize it, their addresses, the address objects that resolve to those,
// the groups of those objects, and the policies that apply to the hosts.
func (w *secWorld) endpoints(svc graph.ObjectID) []string {
	hosts := w.walk(svc, "REALIZED_BY")
	var all [][]string
	all = append(all, hosts)
	for _, h := range hosts {
		id := w.ids[h]
		ips := w.walk(id, "<PART_OF", "<ASSIGNED_TO")
		objs := w.walk(w.ids[h], "<PART_OF", "<ASSIGNED_TO", "<RESOLVES_TO")
		var groups []string
		for _, o := range objs {
			groups = append(groups, w.walk(w.ids[o], "MEMBER_OF")...)
		}
		all = append(all, ips, objs, groups, w.walk(id, "<APPLIES_TO"))
	}
	return union(all...)
}

// rulesFrom are the rules that name one of the endpoints at the end of the link: the rules of a policy that applies to the host count too.
func (w *secWorld) rulesNaming(link string, endpoints []string) map[string]bool {
	out := map[string]bool{}
	for _, e := range endpoints {
		for _, r := range w.walk(w.ids[e], "<"+link) {
			out[r] = true
		}
	}
	return out
}

func (w *secWorld) allowing(a, b graph.ObjectID) []string {
	src := w.rulesNaming("MATCHES_SOURCE", w.endpoints(a))
	dstEndpoints := w.endpoints(b)
	dst := w.rulesNaming("MATCHES_DESTINATION", dstEndpoints)
	// a rule of a policy that applies to the target counts as naming the target (the policy of B is the destination of its own rules)
	for _, e := range dstEndpoints {
		for _, p := range w.walk(w.ids[e], "<APPLIES_TO") {
			for _, r := range w.walk(w.ids[p], "<PART_OF") {
				dst[r] = true
			}
		}
	}
	var out []string
	for r := range src {
		if dst[r] && w.attr(w.ids[r], "action") == "accept" {
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out
}

// [REQ-1561]
// Device rules, a cloud security group and a Kubernetes network policy are asked the same way.
func TestV2SecurityRuleThatLetsServiceAReachServiceB(t *testing.T) {
	w := newSecWorld(t)
	w.want("the rule from A to B on the device and in the cloud", w.allowing(w.svcA, w.svcB), "rule-allow-ab", "sg-b-r1")
	w.want("no rule lets A reach C: the rule between them drops", w.allowing(w.svcA, w.svcC))
	w.want("no rule lets B reach A", w.allowing(w.svcB, w.svcA))
	w.want("the Kubernetes rule between two services", w.allowing(w.ids["svc-k-a"], w.ids["svc-k-b"]), "np-b-r1")
	w.want("the zones of the allow rule", sorted(append(w.walk(w.allowAB, "FROM_ZONE"), w.walk(w.allowAB, "TO_ZONE")...)), "zone-in", "zone-out")
}

// expand names the addresses a rule's destination stands for: the addresses named directly, those of the address objects, and those of the
// objects in the groups.
func (w *secWorld) expand(rule graph.ObjectID) []string {
	var out []string
	for _, d := range w.walk(rule, "MATCHES_DESTINATION") {
		id := w.ids[d]
		out = append(out, w.walk(id, "RESOLVES_TO")...)
		for _, m := range w.walk(id, "<MEMBER_OF") {
			out = append(out, w.walk(w.ids[m], "RESOLVES_TO")...)
		}
		if len(w.walk(id, "RESOLVES_TO")) == 0 && len(w.walk(id, "<MEMBER_OF")) == 0 {
			out = append(out, d)
		}
	}
	return union(out)
}

// [REQ-1561]
// The rules that lose their target with a server.
func TestV2SecurityRulesThatLoseTheirTargetWhenAServerIsTakenAway(t *testing.T) {
	w := newSecWorld(t)
	addrOf := func(vm graph.ObjectID) map[string]bool { return set(w.walk(vm, "<PART_OF", "<ASSIGNED_TO")) }
	lost := func(vm graph.ObjectID) (whole, partly []string) {
		gone := addrOf(vm)
		for _, rule := range []graph.ObjectID{w.allowAB, w.dropAC} {
			exp := w.expand(rule)
			n := 0
			for _, a := range exp {
				if gone[a] {
					n++
				}
			}
			switch {
			case n == 0:
			case n == len(exp):
				whole = append(whole, w.reverse(rule))
			default:
				partly = append(partly, w.reverse(rule))
			}
		}
		return
	}
	whole, partly := lost(w.vmC)
	w.want("rules whose whole target goes with server C", whole, "rule-drop-ac")
	w.want("rules that lose a part of the target with server C", partly)
	whole, _ = lost(w.vmB)
	w.want("rules whose whole target goes with server B", whole, "rule-allow-ab")
}

func (w *secWorld) reverse(id graph.ObjectID) string {
	for name, v := range w.ids {
		if v == id {
			return name
		}
	}
	return ""
}

// [REQ-1562]
// The content of rules and objects.
func TestV2SecurityObjectsAreConfidentialAndNamedWithoutTheirContent(t *testing.T) {
	s := newSynth(t)
	for _, c := range []struct {
		typeName string
		props    []string
	}{{"SecurityRule", []string{"action", "protocol", "source_ports", "destination_ports", "hit_count"}}, {"AddressObject", []string{"value", "address_kind"}},
		{"ServiceObject", []string{"destination_ports"}}, {"NatRule", []string{"translated_address"}}} {
		ot, ok := s.reg.ObjectTypeByName(c.typeName)
		if !ok {
			t.Fatalf("no object type %s", c.typeName)
		}
		for _, name := range c.props {
			p, ok := s.propOf(ot.ID, name)
			if !ok {
				t.Fatalf("%s has no property %s", c.typeName, name)
			}
			if p.Sensitivity != "confidential" {
				t.Errorf("%s.%s is %q, want confidential", c.typeName, name, p.Sensitivity)
			}
		}
	}
}
