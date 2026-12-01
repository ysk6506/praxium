package main

import (
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/contract"
)

// Light checks of the manifests of deploy/kubernetes (ADR-0136, REQ-729 to REQ-733). They read the files; no cluster is
// asked. What they hold: the arguments are flags the programs really have (kmfmanifest_test.go), the probes are
// routes of the contract (here too), the security settings are all there, no image is a real one, and nothing looks
// like a secret (kmfsecurity_test.go).

func kmfRoot(t *testing.T) string { return filepath.Join(repoRoot(t), "deploy", "kubernetes") }

// kmfYAMLFiles are the YAML files of deploy/kubernetes, relative to it. The folders named secrets (what you make and
// .gitignore keeps out) are not read.
func kmfYAMLFiles(t *testing.T) []string {
	t.Helper()
	root := kmfRoot(t)
	var out []string
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case e.IsDir() && e.Name() == "secrets":
			return filepath.SkipDir
		case !e.IsDir() && strings.HasSuffix(path, ".yaml"):
			rel, _ := filepath.Rel(root, path)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil || len(out) == 0 {
		t.Fatalf("no manifest found under deploy/kubernetes: %v", err)
	}
	return out
}

func kmfParseFile(t *testing.T, rel string) []*kmfNode {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(kmfRoot(t), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	docs, err := kmfParseAll(string(data))
	if err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return docs
}

// kmfPodPaths is where a kind of workload keeps its pod spec.
var kmfPodPaths = map[string][]string{
	"Pod":         {"spec"},
	"StatefulSet": {"spec", "template", "spec"},
	"Deployment":  {"spec", "template", "spec"},
	"DaemonSet":   {"spec", "template", "spec"},
	"Job":         {"spec", "template", "spec"},
	"CronJob":     {"spec", "jobTemplate", "spec", "template", "spec"},
}

// kmfPod is the pod spec of one workload of one file.
type kmfPod struct {
	file, kind, name string
	doc, spec        *kmfNode
}

func kmfPods(t *testing.T) []kmfPod {
	t.Helper()
	var out []kmfPod
	for _, rel := range kmfYAMLFiles(t) {
		for _, doc := range kmfParseFile(t, rel) {
			kind := doc.kmfStr("kind")
			path, ok := kmfPodPaths[kind]
			if !ok {
				continue
			}
			spec := doc.kmfAt(path...)
			if spec == nil {
				t.Fatalf("%s: the %s has no pod spec", rel, kind)
			}
			out = append(out, kmfPod{file: rel, kind: kind, name: doc.kmfStr("metadata", "name"), doc: doc, spec: spec})
		}
	}
	return out
}

// kmfContainers are the init containers and then the containers of a pod.
func kmfContainers(p kmfPod) []*kmfNode {
	return append(append([]*kmfNode{}, p.spec.kmfSeq("initContainers")...), p.spec.kmfSeq("containers")...)
}

// kmfFind is the container with the name, of the workload in the file.
func kmfFind(t *testing.T, file, container string) (kmfPod, *kmfNode) {
	t.Helper()
	for _, p := range kmfPods(t) {
		if p.file != file {
			continue
		}
		for _, c := range kmfContainers(p) {
			if c.kmfStr("name") == container {
				return p, c
			}
		}
	}
	t.Fatalf("%s has no container %s", file, container)
	return kmfPod{}, nil
}

// kmfMountOf is the volume mount of the container that holds the path (the longest mountPath that is the path or a folder above it).
func kmfMountOf(c *kmfNode, path string) *kmfNode {
	var best *kmfNode
	for _, m := range c.kmfSeq("volumeMounts") {
		mp := m.kmfStr("mountPath")
		if (path == mp || strings.HasPrefix(path, mp+"/")) && (best == nil || len(mp) > len(best.kmfStr("mountPath"))) {
			best = m
		}
	}
	return best
}

// kmfVolume is the volume of the pod with the name.
func kmfVolume(p kmfPod, name string) *kmfNode {
	for _, v := range p.spec.kmfSeq("volumes") {
		if v.kmfStr("name") == name {
			return v
		}
	}
	return nil
}

// TestKmfManifestsReadAndTie: the three folders are there, every file a kustomization names is there, a generator gives no
// value of its own, and a secret is read from the folder that .gitignore keeps out of a commit.
//
// [REQ-730]
func TestKmfManifestsReadAndTie(t *testing.T) {
	var kustomizations int
	for _, rel := range kmfYAMLFiles(t) {
		for _, doc := range kmfParseFile(t, rel) {
			if doc.kmfStr("kind") != "Kustomization" {
				continue
			}
			kustomizations++
			dir := filepath.Dir(filepath.Join(kmfRoot(t), filepath.FromSlash(rel)))
			for _, res := range doc.kmfStrs("resources") {
				if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(res))); err != nil {
					t.Errorf("%s: the resource %s is not there", rel, res)
				}
			}
			kmfCheckGenerators(t, rel, dir, doc)
		}
	}
	if kustomizations != 3 {
		t.Errorf("found %d kustomizations, want base, with-postgres and bootstrap", kustomizations)
	}
	ignore, err := os.ReadFile(filepath.Join(repoRoot(t), ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"deploy/kubernetes/**/secrets/", "praxium-image_*.tar"} {
		if !strings.Contains("\n"+string(ignore)+"\n", "\n"+want+"\n") {
			t.Errorf(".gitignore has no line %q: the files of the secrets and the saved image would be committed", want)
		}
	}
	kinds := map[string]bool{}
	for _, p := range kmfPods(t) {
		kinds[p.file+" "+p.kind+" "+p.name] = true
	}
	for _, want := range []string{
		"base/statefulset.yaml StatefulSet praxium",
		"with-postgres/postgres.yaml StatefulSet praxium-postgres",
		"bootstrap/pod.yaml Pod praxium-bootstrap",
	} {
		if !kinds[want] {
			t.Errorf("the workload %q is not found: the checks of the pods would read nothing", want)
		}
	}
}

// kmfCheckGenerators: a generator reads files and never writes a value into the kustomization, and the files that are in
// the repository are there (those under secrets/ are what you make).
func kmfCheckGenerators(t *testing.T, rel, dir string, doc *kmfNode) {
	t.Helper()
	for _, gen := range []string{"secretGenerator", "configMapGenerator"} {
		for _, g := range doc.kmfSeq(gen) {
			if g.kmfAt("literals") != nil || g.kmfAt("envs") != nil {
				t.Errorf("%s: %s %s gives a value in the kustomization: read it from a file", rel, gen, g.kmfStr("name"))
			}
			for _, f := range g.kmfStrs("files") {
				src := f[strings.LastIndex(f, "=")+1:]
				if strings.HasPrefix(src, "secrets/") {
					continue
				}
				if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(src))); err != nil {
					t.Errorf("%s: %s %s reads %s, which is not there", rel, gen, g.kmfStr("name"), src)
				}
			}
			if gen == "secretGenerator" {
				for _, f := range g.kmfStrs("files") {
					if !strings.Contains(f, "=secrets/") && !strings.HasPrefix(f, "secrets/") {
						t.Errorf("%s: the secret %s reads %s from outside secrets/, which .gitignore does not cover", rel, g.kmfStr("name"), f)
					}
				}
			}
		}
	}
}

var kmfEnvRef = regexp.MustCompile(`\$\(([A-Za-z_][A-Za-z0-9_]*)\)`)

// kmfPodName stands for what Kubernetes puts in place of a $(NAME) reference of the arguments: the only one they use is
// the pod's name, which for the one pod of the StatefulSet is its name and the number 0.
const kmfPodName = "praxium-0"

// kmfServeArgs parses the arguments of the server container with the flags of api serve itself, with the references to
// the container's environment filled in as Kubernetes fills them.
func kmfServeArgs(t *testing.T, c *kmfNode) serveOptions {
	t.Helper()
	args := c.kmfStrs("args")
	if len(args) < 2 || args[0] != "api" || args[1] != "serve" {
		t.Fatalf("the args of the server begin %v, want api serve", args)
	}
	var rest []string
	for _, a := range args[2:] {
		a = kmfEnvRef.ReplaceAllString(a, kmfPodName)
		if !strings.HasPrefix(a, "-") {
			t.Fatalf("the argument %q is not a flag: write every flag as -name=value", a)
		}
		rest = append(rest, a)
	}
	o, err := parseServe(rest)
	if err != nil {
		t.Fatalf("api serve does not take these arguments: %v", err)
	}
	return o
}

// TestKmfServerArgsAreFlagsOfApiServe (a): the flags of the server container are the ones the program has, and they pass
// the checks the program makes before it opens anything.
//
// [REQ-730]
func TestKmfServerArgsAreFlagsOfApiServe(t *testing.T) {
	_, c := kmfFind(t, "base/statefulset.yaml", "praxium")
	o := kmfServeArgs(t, c)
	d, _, cancel := apiDeps(nil, nil)
	defer cancel()
	if !o.modeSet || o.mode != "production" {
		t.Errorf("-mode=production must be written out, got %q", o.mode)
	}
	if err := checkProduction(o, d); err != nil {
		t.Errorf("a production start refuses these flags: %v", err)
	}
	if err := checkSourceFlags(o); err != nil {
		t.Errorf("the reading of sources refuses these flags: %v", err)
	}
	if o.store != storePostgres || !o.sources.enabled {
		t.Errorf("the server must run on PostgreSQL with -source-ingestion: store %q, ingestion %v", o.store, o.sources.enabled)
	}
	if o.allowUnverifiedDBTLS || o.behindProxy || o.tlsCert == "" {
		t.Error("the server speaks TLS itself and checks the database's certificate: no -allow-unverified-db-tls, no -behind-proxy")
	}
	for _, a := range c.kmfStrs("args") {
		for _, m := range kmfEnvRef.FindAllStringSubmatch(a, -1) {
			if !kmfHasEnv(c, m[1]) {
				t.Errorf("%s uses $(%s), which the container does not define", a, m[1])
			}
		}
	}
	// The runs are held under the pod's name, which the pod of the StatefulSet has again when it starts again, so the
	// server that comes back takes its own runs over at once (ADR-0134).
	if o.sources.instance != kmfPodName {
		t.Errorf("the server must hold the runs of the sources as the pod (-instance-name=$(POD_NAME)), not %q", o.sources.instance)
	}
	for _, e := range c.kmfSeq("env") {
		if e.kmfStr("name") == "POD_NAME" && e.kmfStr("valueFrom", "fieldRef", "fieldPath") != "metadata.name" {
			t.Errorf("POD_NAME is not the pod's name: %q", e.kmfStr("valueFrom", "fieldRef", "fieldPath"))
		}
	}
	_, port, _ := net.SplitHostPort(o.addr)
	if got := kmfPort(c, "https"); got != port {
		t.Errorf("-addr listens on %s but the port named https is %q", port, got)
	}
}

func kmfHasEnv(c *kmfNode, name string) bool {
	for _, e := range c.kmfSeq("env") {
		if e.kmfStr("name") == name {
			return true
		}
	}
	return false
}

func kmfPort(c *kmfNode, name string) string {
	for _, p := range c.kmfSeq("ports") {
		if p.kmfStr("name") == name {
			return p.kmfStr("containerPort")
		}
	}
	return ""
}

// TestKmfServerFilesAreMounted: every file or folder a flag names is inside a volume of the container, the data folder
// can be written (praxium ingest import writes to it from the same container), the master key is a memory copy outside
// it, and the key's volume is not the secret.
//
// [REQ-732]
func TestKmfServerFilesAreMounted(t *testing.T) {
	pod, c := kmfFind(t, "base/statefulset.yaml", "praxium")
	o := kmfServeArgs(t, c)
	files := map[string]string{
		"-tls-cert": o.tlsCert, "-tls-key": o.tlsKey, "-store-dsn-file": o.storeDSNFile,
		"-store-data-dir": o.storeDataDir, "-secrets-key-file": o.sources.keyFile,
	}
	for flagName, path := range files {
		if path == "" || kmfMountOf(c, path) == nil {
			t.Errorf("%s=%q is inside no mountPath of the container", flagName, path)
		}
	}
	if m := kmfMountOf(c, o.storeDataDir); m != nil && m.kmfStr("readOnly") == "true" {
		t.Error("the data folder is mounted read-only, but praxium ingest import and secret put write to it")
	}
	if strings.HasPrefix(o.sources.keyFile, o.storeDataDir+"/") {
		t.Error("the master key file is inside the data folder: it must be outside it")
	}
	m := kmfMountOf(c, o.sources.keyFile)
	if m == nil {
		return
	}
	if m.kmfStr("readOnly") != "true" {
		t.Error("the master key volume is not mounted read-only")
	}
	v := kmfVolume(pod, m.kmfStr("name"))
	if v == nil || v.kmfStr("emptyDir", "medium") != "Memory" || v.kmfAt("secret") != nil {
		t.Errorf("the master key the server reads must be the copy in a memory volume (ADR-0136), not the secret volume %q", m.kmfStr("name"))
	}
}

// TestKmfBootstrapArgsAreFlagsOfAdminBootstrap: the one-off pod runs the real command with the flags it has, on the same
// DSN file of the same secret as the server.
//
// [REQ-733]
func TestKmfBootstrapArgsAreFlagsOfAdminBootstrap(t *testing.T) {
	bpod, bc := kmfFind(t, "bootstrap/pod.yaml", "bootstrap")
	args := bc.kmfStrs("args")
	if len(args) < 2 || args[0] != "admin" || args[1] != "bootstrap" {
		t.Fatalf("the args of the bootstrap pod begin %v, want admin bootstrap", args)
	}
	var o adminOptions
	fl := newAdminFlags("bootstrap", &o)
	if err := fl.Parse(args[2:]); err != nil || fl.NArg() != 0 {
		t.Fatalf("admin bootstrap does not take these arguments: %v (%d left over)", err, fl.NArg())
	}
	if o.name == "" || o.store != storePostgres || o.storeDSNFile == "" {
		t.Errorf("bootstrap needs -name, -store=postgres and -store-dsn-file: %+v", o)
	}
	spod, sc := kmfFind(t, "base/statefulset.yaml", "praxium")
	so := kmfServeArgs(t, sc)
	if o.storeDSNFile != so.storeDSNFile {
		t.Errorf("the bootstrap pod reads %s but the server reads %s", o.storeDSNFile, so.storeDSNFile)
	}
	bm, sm := kmfMountOf(bc, o.storeDSNFile), kmfMountOf(sc, so.storeDSNFile)
	if bm == nil || sm == nil {
		t.Fatal("a DSN file is inside no mountPath")
	}
	bsec := kmfVolume(bpod, bm.kmfStr("name")).kmfStr("secret", "secretName")
	ssec := kmfVolume(spod, sm.kmfStr("name")).kmfStr("secret", "secretName")
	if bsec == "" || bsec != ssec {
		t.Errorf("the DSN comes from the secret %q in the bootstrap pod and %q in the server", bsec, ssec)
	}
}

// kmfProbes are the probes of the server and the path of the contract each one asks.
var kmfProbes = map[string]string{
	"startupProbe": "/v1/health/started", "livenessProbe": "/v1/health/live", "readinessProbe": "/v1/health/ready",
}

// TestKmfProbePathsAreInTheContract (c): the three probes ask the three routes of the contract, over HTTPS to the named
// port, and those routes are the anonymous ones (the kubelet sends no token).
//
// [REQ-730]
func TestKmfProbePathsAreInTheContract(t *testing.T) {
	_, c := kmfFind(t, "base/statefulset.yaml", "praxium")
	doc, err := contract.ParseDocument(contract.OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]contract.Operation{}
	for _, op := range doc.Operations() {
		ops[op.Method+" "+op.Path] = op
	}
	for probe, want := range kmfProbes {
		path := c.kmfStr(probe, "httpGet", "path")
		if path != want {
			t.Errorf("%s asks %q, want %q", probe, path, want)
		}
		op, ok := ops["GET "+path]
		if !ok || !op.Safe || len(op.Roles) != 1 || op.Roles[0] != "anonymous" {
			t.Errorf("%s: GET %s is not an anonymous safe operation of the contract: %+v", probe, path, op)
		}
		if c.kmfStr(probe, "httpGet", "scheme") != "HTTPS" || kmfPort(c, c.kmfStr(probe, "httpGet", "port")) == "" {
			t.Errorf("%s must ask over HTTPS the port of a container port that has that name", probe)
		}
	}
}
