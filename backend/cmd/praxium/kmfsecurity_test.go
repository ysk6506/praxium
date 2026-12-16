package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The checks of the security settings, the images and the values of deploy/kubernetes, the Containerfile and the script
// that builds the image (ADR-0136). The reader and the other checks are in kmfyaml_test.go and kmfmanifest_test.go.

// kmfUser is the number the server and the image run as (ADR-0136: no user database in the image, so a number).
const kmfUser = "65532"

// TestKmfSecuritySettings (b): no pod or container of the folder leaves out a setting of the "restricted" Pod Security
// Standard, and none turns on what that standard forbids.
//
// [REQ-731]
func TestKmfSecuritySettings(t *testing.T) {
	for _, p := range kmfPods(t) {
		where := p.file + " " + p.name
		kmfCheckPod(t, where, p)
		for _, c := range kmfContainers(p) {
			kmfCheckContainer(t, where+"/"+c.kmfStr("name"), c)
		}
	}
}

func kmfCheckPod(t *testing.T, where string, p kmfPod) {
	t.Helper()
	for _, key := range []string{"automountServiceAccountToken", "enableServiceLinks"} {
		if got := p.spec.kmfStr(key); got != "false" {
			t.Errorf("%s: %s is %q, want false", where, key, got)
		}
	}
	for _, key := range []string{"hostNetwork", "hostPID", "hostIPC", "shareProcessNamespace"} {
		if got := p.spec.kmfStr(key); got != "" && got != "false" {
			t.Errorf("%s: %s is %s", where, key, got)
		}
	}
	sc := p.spec.kmfAt("securityContext")
	if sc.kmfStr("runAsNonRoot") != "true" || sc.kmfStr("seccompProfile", "type") != "RuntimeDefault" {
		t.Errorf("%s: the pod needs runAsNonRoot: true and seccompProfile RuntimeDefault", where)
	}
	if n, err := strconv.Atoi(sc.kmfStr("fsGroup")); err != nil || n == 0 {
		t.Errorf("%s: fsGroup is %q, want a user number that is not 0", where, sc.kmfStr("fsGroup"))
	}
	for _, v := range p.spec.kmfSeq("volumes") {
		if v.kmfAt("hostPath") != nil {
			t.Errorf("%s: the volume %s is a hostPath", where, v.kmfStr("name"))
		}
		if mode := v.kmfStr("secret", "defaultMode"); v.kmfAt("secret") != nil {
			kmfCheckSecretMode(t, where+" volume "+v.kmfStr("name"), mode)
		}
	}
	// One server and one database: a second server would write to the data folder of the first.
	if got := p.doc.kmfStr("spec", "replicas"); p.kind == "StatefulSet" && got != "1" {
		t.Errorf("%s: replicas is %q, want 1", where, got)
	}
}

// kmfCheckSecretMode: the files of a secret volume are for their owner and group at most (0440): the kubelet gives them to
// the group of fsGroup, and nobody else is to read them.
func kmfCheckSecretMode(t *testing.T, where, mode string) {
	t.Helper()
	n, err := strconv.ParseUint(mode, 8, 32)
	if err != nil || n&^0o440 != 0 {
		t.Errorf("%s: defaultMode is %q, want 0440 or tighter (octal, written with its leading 0)", where, mode)
	}
}

func kmfCheckContainer(t *testing.T, where string, c *kmfNode) {
	t.Helper()
	sc := c.kmfAt("securityContext")
	for key, want := range map[string]string{
		"allowPrivilegeEscalation": "false", "readOnlyRootFilesystem": "true", "runAsNonRoot": "true",
	} {
		if got := sc.kmfStr(key); got != want {
			t.Errorf("%s: securityContext.%s is %q, want %s", where, key, got, want)
		}
	}
	if got := sc.kmfStr("privileged"); got != "" && got != "false" {
		t.Errorf("%s: privileged is %s", where, got)
	}
	if n, err := strconv.Atoi(sc.kmfStr("runAsUser")); err != nil || n == 0 {
		t.Errorf("%s: runAsUser is %q, want a user number that is not 0", where, sc.kmfStr("runAsUser"))
	}
	if drop := sc.kmfStrs("capabilities", "drop"); len(drop) != 1 || drop[0] != "ALL" || sc.kmfAt("capabilities", "add") != nil {
		t.Errorf("%s: capabilities must drop ALL and add nothing, got drop %v", where, drop)
	}
	if sc.kmfStr("seccompProfile", "type") != "RuntimeDefault" {
		t.Errorf("%s: seccompProfile.type is %q, want RuntimeDefault", where, sc.kmfStr("seccompProfile", "type"))
	}
	for _, kind := range []string{"requests", "limits"} {
		for _, res := range []string{"cpu", "memory"} {
			if c.kmfStr("resources", kind, res) == "" {
				t.Errorf("%s: resources.%s.%s is not set", where, kind, res)
			}
		}
	}
	for _, port := range c.kmfSeq("ports") {
		if port.kmfAt("hostPort") != nil {
			t.Errorf("%s: a hostPort is set", where)
		}
	}
}

// TestKmfNamespaceServiceAndAccount: the namespace enforces the standard, the service is reachable inside the cluster
// only, and no account the folder makes is given a token.
//
// [REQ-731]
func TestKmfNamespaceServiceAndAccount(t *testing.T) {
	seen := map[string]int{}
	for _, rel := range kmfYAMLFiles(t) {
		for _, doc := range kmfParseFile(t, rel) {
			kind := doc.kmfStr("kind")
			seen[kind]++
			switch kind {
			case "Namespace":
				if got := doc.kmfStr("metadata", "labels", "pod-security.kubernetes.io/enforce"); got != "restricted" {
					t.Errorf("%s: the namespace enforces %q, want restricted", rel, got)
				}
			case "Service":
				if got := doc.kmfStr("spec", "type"); got != "ClusterIP" {
					t.Errorf("%s: the service %s is %q, want ClusterIP", rel, doc.kmfStr("metadata", "name"), got)
				}
			case "ServiceAccount":
				if doc.kmfStr("automountServiceAccountToken") != "false" {
					t.Errorf("%s: the account %s may be given a token", rel, doc.kmfStr("metadata", "name"))
				}
			}
		}
	}
	for _, kind := range []string{"Namespace", "Service", "ServiceAccount"} {
		if seen[kind] == 0 {
			t.Errorf("no %s found: the check would read nothing", kind)
		}
	}
}

// TestKmfMasterKeySecretIsOnlyForTheInitContainer (ADR-0136): no container that stays running is given the secret
// volume of the master key; the server reads the 0400 copy.
//
// [REQ-732]
func TestKmfMasterKeySecretIsOnlyForTheInitContainer(t *testing.T) {
	pod, _ := kmfFind(t, "base/statefulset.yaml", "praxium")
	secretVolumes := map[string]bool{}
	for _, v := range pod.spec.kmfSeq("volumes") {
		if strings.Contains(v.kmfStr("secret", "secretName"), "master-key") {
			secretVolumes[v.kmfStr("name")] = true
		}
	}
	if len(secretVolumes) != 1 {
		t.Fatalf("want one volume of the master key secret, found %v", secretVolumes)
	}
	for _, c := range pod.spec.kmfSeq("containers") {
		for _, m := range c.kmfSeq("volumeMounts") {
			if secretVolumes[m.kmfStr("name")] {
				t.Errorf("the container %s mounts the master key secret", c.kmfStr("name"))
			}
		}
	}
	mounted := false
	for _, c := range pod.spec.kmfSeq("initContainers") {
		for _, m := range c.kmfSeq("volumeMounts") {
			mounted = mounted || (secretVolumes[m.kmfStr("name")] && m.kmfStr("readOnly") == "true")
		}
	}
	if !mounted {
		t.Error("no init container mounts the master key secret read-only")
	}
}

// TestKmfHashKeyIsACopyInMemoryOfASecretThatTheOperatorMakesOnce (ADR-0244, ADR-0248): the server is given the hash key
// file of the installation, so that a new KG is not left without one (the image has no user configuration folder, and a key
// made somewhere that is lost with the pod would leave the later runs unable to check a hash). The file is a 0400 copy in
// the memory volume of the keys, read-only for the server; only an init container mounts the secret it is copied from, and
// the kustomization reads that secret from a file of the operator, under secrets/, as it does the master key.
//
// [REQ-732]
func TestKmfHashKeyIsACopyInMemoryOfASecretThatTheOperatorMakesOnce(t *testing.T) {
	pod, c := kmfFind(t, "base/statefulset.yaml", "praxium")
	o := kmfServeArgs(t, c)
	path := o.sources.hashKeyFile
	if path == "" {
		t.Fatal("the server is not given -hash-key-file: a new KG would stop with secret_hash_key_missing")
	}
	if strings.HasPrefix(path, o.storeDataDir+"/") || path == o.sources.keyFile {
		t.Errorf("the hash key file %s is inside the data folder or is the master key file", path)
	}
	m := kmfMountOf(c, path)
	if m == nil || m.kmfStr("readOnly") != "true" {
		t.Fatalf("the hash key file %s is not inside a read-only mount of the server", path)
	}
	if v := kmfVolume(pod, m.kmfStr("name")); v == nil || v.kmfStr("emptyDir", "medium") != "Memory" || v.kmfAt("secret") != nil {
		t.Errorf("the hash key the server reads must be the copy in a memory volume, not the secret volume %q", m.kmfStr("name"))
	}
	secretName := ""
	volumes := map[string]bool{}
	for _, v := range pod.spec.kmfSeq("volumes") {
		if name := v.kmfStr("secret", "secretName"); strings.Contains(name, "hash-key") {
			volumes[v.kmfStr("name")], secretName = true, name
		}
	}
	if len(volumes) != 1 {
		t.Fatalf("want one volume of the hash key secret, found %v", volumes)
	}
	for _, rc := range pod.spec.kmfSeq("containers") {
		for _, vm := range rc.kmfSeq("volumeMounts") {
			if volumes[vm.kmfStr("name")] {
				t.Errorf("the container %s mounts the hash key secret", rc.kmfStr("name"))
			}
		}
	}
	copied := false
	for _, ic := range pod.spec.kmfSeq("initContainers") {
		for _, vm := range ic.kmfSeq("volumeMounts") {
			script := strings.Join(ic.kmfStrs("command"), " ")
			copied = copied || (volumes[vm.kmfStr("name")] && vm.kmfStr("readOnly") == "true" && strings.Contains(script, "chmod 0400") && strings.Contains(script, filepath.Base(path)))
		}
	}
	if !copied {
		t.Errorf("no init container copies the hash key secret read-only to %s with the mode 0400", path)
	}
	for _, doc := range kmfParseFile(t, "base/kustomization.yaml") {
		for _, g := range doc.kmfSeq("secretGenerator") {
			if g.kmfStr("name") == secretName && strings.Join(g.kmfStrs("files"), " ") == "hash.key=secrets/hash.key" {
				return
			}
		}
	}
	t.Errorf("base/kustomization.yaml makes no secret %s from secrets/hash.key", secretName)
}

const kmfRegistry = "registry.example.test/"

// TestKmfImagesAreNamedForTheRegistryOfTheInstaller: every image is a placeholder name on example.test with a tag that is
// not latest, and the kustomization of the folder the workload is in has an entry for it, so the one place to change is
// the images list.
//
// [REQ-730]
func TestKmfImagesAreNamedForTheRegistryOfTheInstaller(t *testing.T) {
	listed := map[string]map[string]bool{}
	for _, rel := range kmfYAMLFiles(t) {
		for _, doc := range kmfParseFile(t, rel) {
			if doc.kmfStr("kind") != "Kustomization" {
				continue
			}
			names := map[string]bool{}
			for _, img := range doc.kmfSeq("images") {
				name := img.kmfStr("name")
				if !strings.HasPrefix(name, kmfRegistry) || img.kmfStr("newName") == "" || img.kmfStr("newTag") == "latest" {
					t.Errorf("%s: the image entry %q is not a placeholder with a fixed tag", rel, name)
				}
				names[name] = true
			}
			listed[filepath.Dir(rel)] = names
		}
	}
	for _, p := range kmfPods(t) {
		for _, c := range kmfContainers(p) {
			name, tag, ok := strings.Cut(c.kmfStr("image"), ":")
			if !ok || tag == "" || tag == "latest" || !strings.HasPrefix(name, kmfRegistry) {
				t.Errorf("%s %s: the image %q must be %sNAME:TAG with a tag that is not latest", p.file, c.kmfStr("name"), c.kmfStr("image"), kmfRegistry)
			}
			if !listed[filepath.Dir(p.file)][name] {
				t.Errorf("%s %s: the kustomization of its folder has no images entry for %s", p.file, c.kmfStr("name"), name)
			}
		}
	}
	for name := range listed["base"] {
		if !listed["with-postgres"][name] {
			t.Errorf("with-postgres has no images entry for %s, which base has: it is the folder you change", name)
		}
	}
}

// TestKmfContainerfileMatchesTheManifests: the image is built from nothing, runs as the number the manifests run the
// server as, and starts the program.
//
// [REQ-729]
func TestKmfContainerfileMatchesTheManifests(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "Containerfile"))
	if err != nil {
		t.Fatal(err)
	}
	var instr []string
	for _, line := range strings.Split(string(data), "\n") {
		if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "org.opencontainers") && !strings.HasPrefix(l, "LABEL") {
			instr = append(instr, l)
		}
	}
	has := func(want string) bool {
		for _, l := range instr {
			if l == want {
				return true
			}
		}
		return false
	}
	if !has("FROM scratch") || !has("USER "+kmfUser+":"+kmfUser) || !has(`ENTRYPOINT ["/usr/local/bin/praxium"]`) {
		t.Errorf("the Containerfile must be FROM scratch, USER %s:%s and run /usr/local/bin/praxium: %q", kmfUser, kmfUser, instr)
	}
	for _, l := range instr {
		if strings.HasPrefix(l, "RUN ") || strings.HasPrefix(l, "ADD ") {
			t.Errorf("%q: the image is made of COPY only (no shell in it, nothing fetched)", l)
		}
	}
	server, _ := kmfFind(t, "base/statefulset.yaml", "praxium")
	if got := server.spec.kmfStr("securityContext", "runAsUser"); got != kmfUser {
		t.Errorf("the server pod runs as %q, the image as %s", got, kmfUser)
	}
}

// kmfFindings are the shapes of a value that is a secret or an address of somewhere real. The files of the repository
// carry placeholders only (example.test, the file names of secrets/), so any hit is a mistake worth stopping for.
var kmfFindings = []struct {
	name string
	re   *regexp.Regexp
}{
	{"a PEM block", regexp.MustCompile(`-----BEGIN [A-Z ]+-----`)},
	{"an access token of praxium", regexp.MustCompile(`pxm_[A-Za-z0-9]{8,}`)},
	{"a password inside an address", regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`)},
	{"a secret assigned a value", regexp.MustCompile(`(?i)(password|passwd|token|api[_-]?key|secret)["']?\s*[:=]\s*["']?[A-Za-z0-9+/_-]{8,}`)},
	{"a long run of base64 or hex", regexp.MustCompile(`[A-Za-z0-9+_]{40,}`)},
	{"a private or public address", regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)},
}

var kmfURLHost = regexp.MustCompile(`https?://([A-Za-z0-9.-]+)([/:]\S*)?`)

// kmfAllowedAddresses are the addresses that mean "this machine" or "every address" and name no one.
var kmfAllowedAddresses = map[string]bool{"127.0.0.1": true, "0.0.0.0": true}

// kmfScanned are the files whose text is public with the repository, besides deploy/kubernetes.
var kmfScanned = []string{"Containerfile", "scripts/build-image.sh", ".gitignore"}

// TestKmfNoSecretLookingValues (d): nothing that is a secret, or an address of a real place, is in the files that install
// Praxium on Kubernetes. The values are made by whoever installs, in folders .gitignore keeps out of a commit.
//
// [REQ-730]
func TestKmfNoSecretLookingValues(t *testing.T) {
	root := repoRoot(t)
	files := append([]string{}, kmfScanned...)
	err := filepath.WalkDir(kmfRoot(t), func(path string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case e.IsDir() && e.Name() == "secrets":
			return filepath.SkipDir
		case !e.IsDir():
			rel, _ := filepath.Rel(root, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			kmfScanLine(t, rel, i+1, line)
		}
	}
	if len(files) < 10 {
		t.Errorf("only %d files were read: the walk found nothing", len(files))
	}
}

func kmfScanLine(t *testing.T, rel string, no int, line string) {
	t.Helper()
	for _, f := range kmfFindings {
		for _, hit := range f.re.FindAllString(line, -1) {
			if f.name == "a private or public address" && kmfAllowedAddresses[hit] {
				continue
			}
			if f.name == "a secret assigned a value" && kmfIsPlaceholderValue(hit) {
				continue
			}
			t.Errorf("%s:%d looks like %s: %q", rel, no, f.name, hit)
		}
	}
	for _, m := range kmfURLHost.FindAllStringSubmatch(line, -1) {
		host := strings.TrimRight(m[1], ".")
		if host != "example.test" && !strings.HasSuffix(host, ".example.test") && !(host == "github.com" && strings.HasPrefix(m[2], "/ysk6506/praxium")) {
			t.Errorf("%s:%d names the host %q: use example.test", rel, no, host)
		}
	}
}

// kmfIsPlaceholderValue says that the "value" a secret key is given is the name of a file, a variable or a field and so no
// secret: secrets/dsn, $(POD_NAME), the path of a file inside the container, or the variable of psql (:'name') that the
// script of the first start reads the password from.
func kmfIsPlaceholderValue(hit string) bool {
	i := strings.IndexAny(hit, ":=")
	val := strings.TrimSpace(hit[i+1:])
	if strings.HasPrefix(val, "'") && hit[i] == ':' {
		return true
	}
	val = strings.Trim(val, `"'`)
	return strings.HasPrefix(val, "secrets/") || strings.HasPrefix(val, "/") || strings.HasPrefix(val, "$")
}
