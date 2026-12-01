package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The script that builds the image (scripts/build-image.sh, ADR-0136), run with a stand-in for podman that writes down
// what it is asked and makes no image, so no daemon is needed and nothing is built.

const kmfsName = "praxium_1.2.3_linux_amd64"

// kmfsMember is one entry of a release archive; link makes it a symbolic link.
type kmfsMember struct{ name, body, link string }

func kmfsRelease() []kmfsMember {
	return []kmfsMember{
		{name: kmfsName + "/praxium", body: "program"}, {name: kmfsName + "/LICENSE", body: "license"},
		{name: kmfsName + "/NOTICE", body: "notice"}, {name: kmfsName + "/THIRD_PARTY_NOTICES.md", body: "third"},
	}
}

// kmfsArchive writes a .tar.gz of the members into dir and gives its path and its sha256.
func kmfsArchive(t *testing.T, dir, file string, members []kmfsMember) (path, sum string) {
	t.Helper()
	var raw bytes.Buffer
	gz := gzip.NewWriter(&raw)
	tw := tar.NewWriter(gz)
	for _, m := range members {
		when := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
		h := &tar.Header{Name: m.name, Mode: 0o755, Size: int64(len(m.body)), Typeflag: tar.TypeReg, ModTime: when}
		if m.link != "" {
			h = &tar.Header{Name: m.name, Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: m.link, ModTime: when}
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(m.body)); err != nil && m.link == "" {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, file)
	if err := os.WriteFile(path, raw.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, fmt.Sprintf("%x", sha256.Sum256(raw.Bytes()))
}

// kmfsShim is what the stand-in for podman does: it writes its arguments to the log, says what it was given to build from,
// and for save makes a file.
const kmfsShim = `#!/bin/bash
echo "$*" >> "$KMF_LOG"
case "$1" in
  info) exit 0 ;;
  build) ctx="${@: -1}"; ls -1 "$ctx" >> "$KMF_LOG"; stat -c '%a %n' "$ctx/praxium" "$ctx/LICENSE" >> "$KMF_LOG" ;;
  save) while [ $# -gt 0 ]; do if [ "$1" = --output ]; then printf image > "$2"; fi; shift; done ;;
esac
`

// kmfsTools makes the folder that is the whole PATH of a run: the programs the script uses and, if asked, the stand-in.
func kmfsTools(t *testing.T, withPodman bool) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"tar", "gzip", "sha256sum", "awk", "grep", "sed", "sort", "dirname", "basename", "mktemp", "rm", "chmod", "stat", "ls"} {
		if err := os.Symlink(kmfsProgram(t, name), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if withPodman {
		if err := os.WriteFile(filepath.Join(dir, "podman"), []byte(kmfsShim), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// kmfsProgram is the program of that name in the system folders (a wrapper that a developer's PATH may put in front of it is
// not the program), or else the first one on the PATH.
func kmfsProgram(t *testing.T, name string) string {
	t.Helper()
	for _, dir := range []string{"/usr/bin", "/bin"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			return filepath.Join(dir, name)
		}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("the script needs %s: %v", name, err)
	}
	return path
}

type kmfsRun struct {
	code           int
	stdout, stderr string
	log, tmp       string
}

// kmfsExec runs the script with the tools folder as the PATH, a folder of its own for temporary files and a log.
func kmfsExec(t *testing.T, tools string, args ...string) kmfsRun {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	tmp, logFile := t.TempDir(), filepath.Join(t.TempDir(), "log")
	cmd := exec.Command(bash, append([]string{filepath.Join(repoRoot(t), "scripts", "build-image.sh")}, args...)...)
	cmd.Env = []string{"PATH=" + tools, "TMPDIR=" + tmp, "KMF_LOG=" + logFile}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	log, _ := os.ReadFile(logFile)
	return kmfsRun{code: code, stdout: stdout.String(), stderr: stderr.String(), log: string(log), tmp: tmp}
}

// TestKmfBuildImageScriptBuildsFromTheArchive: from a release archive that has the program and the three license files the
// script builds with no network, from the Containerfile of the repository, on a context that holds those four files and
// nothing else (the program may be run and read, nobody may write it), and saves one file; it leaves nothing behind.
//
// [REQ-729]
func TestKmfBuildImageScriptBuildsFromTheArchive(t *testing.T) {
	dir := t.TempDir()
	archive, sum := kmfsArchive(t, dir, kmfsName+".tar.gz", kmfsRelease())
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sum+"  "+kmfsName+".tar.gz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "image.tar")
	r := kmfsExec(t, kmfsTools(t, true), "--archive", archive, "--out", out, "--tag", "registry.example.test/praxium:1.2.3", "--tool", "podman")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	build := "build --network none --platform linux/amd64 --build-arg VERSION=1.2.3 --file " + filepath.Join(repoRoot(t), "Containerfile") + " --tag registry.example.test/praxium:1.2.3 "
	for _, want := range []string{build, "\nLICENSE\nNOTICE\nTHIRD_PARTY_NOTICES.md\npraxium\n", "555 ", "/praxium\n", "444 ", "/LICENSE\n", "save --format oci-archive --output " + out} {
		if !strings.Contains(r.log, want) {
			t.Errorf("the log of the tool lacks %q:\n%s", want, r.log)
		}
	}
	if data, err := os.ReadFile(out); err != nil || string(data) != "image" {
		t.Errorf("the image file is not saved: %v", err)
	}
	if !strings.Contains(r.stdout, "sha256") {
		t.Errorf("the checksum of the saved file is not printed:\n%s", r.stdout)
	}
	if left, _ := filepath.Glob(filepath.Join(r.tmp, "*")); len(left) != 0 {
		t.Errorf("the script left %v behind", left)
	}
}

// TestKmfBuildImageScriptRefuses: what is not a plain release archive, an archive that does not match its sums, a file that
// is there, and a machine with no working container tool end the script before anything is built, with a message that
// says why; a wrong command line ends it with 2.
//
// [REQ-729]
func TestKmfBuildImageScriptRefuses(t *testing.T) {
	good := func(t *testing.T, dir string) string {
		path, _ := kmfsArchive(t, dir, kmfsName+".tar.gz", kmfsRelease())
		return path
	}
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string) []string
		tools bool
		code  int
		want  string
	}{
		{"no tool", func(t *testing.T, d string) []string { return []string{"--archive", good(t, d)} }, false, 1, "no container tool works"},
		{"a tool that is not there", func(t *testing.T, d string) []string { return []string{"--archive", good(t, d), "--tool", "docker"} }, true, 1, "docker does not work"},
		{"sums that differ", func(t *testing.T, d string) []string {
			path := good(t, d)
			os.WriteFile(filepath.Join(d, "SHA256SUMS"), []byte(strings.Repeat("0", 64)+"  "+kmfsName+".tar.gz\n"), 0o644)
			return []string{"--archive", path}
		}, true, 1, "does not match"},
		{"sums that do not list it", func(t *testing.T, d string) []string {
			path := good(t, d)
			os.WriteFile(filepath.Join(d, "SHA256SUMS"), []byte(strings.Repeat("0", 64)+"  other.tar.gz\n"), 0o644)
			return []string{"--archive", path}
		}, true, 1, "is not listed"},
		{"a member too many", func(t *testing.T, d string) []string {
			path, _ := kmfsArchive(t, d, kmfsName+".tar.gz", append(kmfsRelease(), kmfsMember{name: kmfsName + "/extra", body: "x"}))
			return []string{"--archive", path}
		}, true, 1, "must hold exactly"},
		{"a member that is a link", func(t *testing.T, d string) []string {
			members := append(kmfsRelease()[:3], kmfsMember{name: kmfsName + "/THIRD_PARTY_NOTICES.md", link: "/etc/passwd"})
			path, _ := kmfsArchive(t, d, kmfsName+".tar.gz", members)
			return []string{"--archive", path}
		}, true, 1, "must hold exactly"},
		{"not an archive for linux", func(t *testing.T, d string) []string {
			path, _ := kmfsArchive(t, d, "praxium_1.2.3_darwin_arm64.tar.gz", kmfsRelease())
			return []string{"--archive", path}
		}, true, 1, "is not a release archive"},
		{"a version that is not semantic", func(t *testing.T, d string) []string {
			path, _ := kmfsArchive(t, d, "praxium_one_linux_amd64.tar.gz", kmfsRelease())
			return []string{"--archive", path}
		}, true, 1, "semantic versioning"},
		{"an out file that is there", func(t *testing.T, d string) []string {
			os.WriteFile(filepath.Join(d, "image.tar"), []byte("old"), 0o644)
			return []string{"--archive", good(t, d), "--out", filepath.Join(d, "image.tar")}
		}, true, 1, "is there already"},
		{"no archive", func(t *testing.T, d string) []string { return nil }, true, 2, "--archive is required"},
		{"a tool that is neither", func(t *testing.T, d string) []string { return []string{"--archive", good(t, d), "--tool", "buildah"} }, true, 2, "podman or docker"},
		{"an argument it does not know", func(t *testing.T, d string) []string { return []string{"--push"} }, true, 2, "unknown argument"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := kmfsExec(t, kmfsTools(t, c.tools), c.setup(t, t.TempDir())...)
			if r.code != c.code || !strings.Contains(r.stderr, c.want) {
				t.Errorf("exit %d, stderr %q; want exit %d with %q", r.code, r.stderr, c.code, c.want)
			}
			if strings.Contains(r.log, "build ") || strings.Contains(r.log, "save ") {
				t.Errorf("the tool was asked to build or save:\n%s", r.log)
			}
		})
	}
}

func TestKmfBuildImageScriptHelp(t *testing.T) {
	r := kmfsExec(t, kmfsTools(t, false), "--help")
	if r.code != 0 || !strings.Contains(r.stdout, "--network none") || !strings.Contains(r.stdout, "Exit codes") {
		t.Errorf("--help: exit %d\n%s", r.code, r.stdout)
	}
}
