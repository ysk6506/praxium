package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The script that adds the container images to the release files (scripts/release-images.sh, ADR-0137), run over a
// folder like the one scripts/release-build.sh leaves, with the real scripts/build-image.sh and a stand-in for podman.
// The stand-in writes down what it is asked, makes no image, and saves a small file; when it is asked to run an image it
// prints what the program of the archive that the image was made from is told to report (the file `praxium` of the
// archive holds that version), so a program that reports another version than its archive's name shows.

const rimgVersion = "1.2.3"

// rimgShim is the stand-in for podman. The test chooses what goes wrong with variables of the environment:
// RIMG_INFO_FAIL (podman does not answer), RIMG_BUILD_FAIL=<arch> (that build fails), RIMG_SAVE_FAIL=<end of the tag> (the
// save writes some bytes and fails), RIMG_SAVE_EMPTY=<end of the tag> (the save writes nothing), RIMG_RUN_FAIL (the run
// fails) and RIMG_RUN_OUT (what the run prints, even when empty).
const rimgShim = `#!/bin/bash
echo "$*" >> "$RIMG_LOG"
case "$1" in
  info) [ -z "${RIMG_INFO_FAIL:-}" ] || exit 1 ;;
  build)
    tag=""; platform=""
    for ((i = 1; i < $#; i++)); do
      j=$((i + 1))
      case "${!i}" in --tag) tag="${!j}" ;; --platform) platform="${!j}" ;; esac
    done
    if [ "$platform" = "linux/${RIMG_BUILD_FAIL:-none}" ]; then echo "podman: the build failed" >&2; exit 1; fi
    IFS= read -r reported < "${@: -1}/praxium"
    printf '%s' "$reported" > "$RIMG_LOG.state/$tag"
    ;;
  save)
    out=""
    for ((i = 1; i < $#; i++)); do
      j=$((i + 1))
      if [ "${!i}" = --output ]; then out="${!j}"; fi
    done
    tag="${@: -1}"
    case "$tag" in *"${RIMG_SAVE_EMPTY:-@none}") : > "$out"; exit 0 ;; esac
    printf 'image of %s' "$tag" > "$out"
    case "$tag" in *"${RIMG_SAVE_FAIL:-@none}") echo "podman: the save failed" >&2; exit 1 ;; esac
    ;;
  run)
    if [ -n "${RIMG_RUN_FAIL:-}" ]; then echo "podman: the run failed" >&2; exit 1; fi
    if [ "${RIMG_RUN_OUT+set}" = set ]; then printf '%s' "$RIMG_RUN_OUT"; exit 0; fi
    IFS= read -r reported < "$RIMG_LOG.state/${@: -2:1}"
    printf 'praxium %s\nweb ui:  included\n' "$reported"
    ;;
esac
`

// rimgTools makes the folder that is the whole PATH of a run: the programs the two scripts use and, if asked, the stand-in.
func rimgTools(t *testing.T, withPodman bool) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"bash", "env", "tar", "gzip", "sha256sum", "awk", "grep", "sed", "sort", "dirname", "basename", "mktemp", "rm", "chmod", "mv"} {
		if err := os.Symlink(kmfsProgram(t, name), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if withPodman {
		if err := os.WriteFile(filepath.Join(dir, "podman"), []byte(rimgShim), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// rimgMembers is what a release archive holds: the program (its file says which version the program reports) and the
// three license files, in a folder of the archive's name.
func rimgMembers(base, reported string) []kmfsMember {
	return []kmfsMember{
		{name: base + "/praxium", body: reported}, {name: base + "/LICENSE", body: "license"},
		{name: base + "/NOTICE", body: "notice"}, {name: base + "/THIRD_PARTY_NOTICES.md", body: "third"},
	}
}

// rimgResum writes SHA256SUMS of the folder as scripts/release-build.sh does: one line for each file that is not an
// image, in the order of the names (os.ReadDir gives the names in byte order, as sort in the C locale does).
func rimgResum(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, e := range entries {
		if e.Name() == "SHA256SUMS" || strings.HasPrefix(e.Name(), "praxium-image_") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, fmt.Sprintf("%x  %s\n", sha256.Sum256(data), e.Name()))
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(strings.Join(lines, "")), 0o644); err != nil {
		t.Fatal(err)
	}
}

// rimgRelease makes the folder that the release build leaves for a version: the archives of the targets and SHA256SUMS.
func rimgRelease(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	for _, target := range []string{"linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64"} {
		base := "praxium_" + version + "_" + target
		kmfsArchive(t, dir, base+".tar.gz", rimgMembers(base, version))
	}
	if err := os.WriteFile(filepath.Join(dir, "praxium_"+version+"_windows_amd64.zip"), []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	rimgResum(t, dir)
	return dir
}

// rimgSnapshot is the name and the content of everything in the folder, hidden files and links included.
func rimgSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap := map[string]string{}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.Type()&os.ModeSymlink != 0 {
			to, err := os.Readlink(path)
			if err != nil {
				t.Fatal(err)
			}
			snap[e.Name()] = "link to " + to
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		snap[e.Name()] = string(data)
	}
	return snap
}

type rimgResult struct {
	code           int
	stdout, stderr string
	log, tmp       string
}

// rimgExec runs the script with the tools folder as the PATH, a folder of its own for temporary files and a log.
func rimgExec(t *testing.T, tools string, env []string, args ...string) rimgResult {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	tmp, logFile := t.TempDir(), filepath.Join(t.TempDir(), "log")
	if err := os.Mkdir(logFile+".state", 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bash, append([]string{filepath.Join(repoRoot(t), "scripts", "release-images.sh")}, args...)...)
	cmd.Env = append([]string{"PATH=" + tools, "TMPDIR=" + tmp, "RIMG_LOG=" + logFile}, env...)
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
	return rimgResult{code: code, stdout: stdout.String(), stderr: stderr.String(), log: string(log), tmp: tmp}
}

// rimgCalls are the lines of the log of the stand-in that start with the word (podman build, podman run, ...).
func rimgCalls(r rimgResult, word string) []string {
	var calls []string
	for _, line := range strings.Split(r.log, "\n") {
		if strings.HasPrefix(line, word+" ") {
			calls = append(calls, line)
		}
	}
	return calls
}

// rimgNothingLeft fails the test when the script left something in its folder for temporary files.
func rimgNothingLeft(t *testing.T, r rimgResult) {
	t.Helper()
	if left, _ := os.ReadDir(r.tmp); len(left) != 0 {
		t.Errorf("the script left %d things in TMPDIR", len(left))
	}
}

// TestRimgScriptAddsTheTwoImagesAndTheirSums: over the files of a release the script has the stand-in build the amd64 image,
// runs it with no network and checks what it reports, builds the arm64 image and does not run it, and then SHA256SUMS has
// the two new lines in the order of the names, the old lines as they were, and the other files are not touched.
//
// [REQ-734]
func TestRimgScriptAddsTheTwoImagesAndTheirSums(t *testing.T) {
	for _, version := range []string{rimgVersion, "1.2.3-alpha.1"} {
		t.Run(version, func(t *testing.T) {
			dir := rimgRelease(t, version)
			before := rimgSnapshot(t, dir)
			r := rimgExec(t, rimgTools(t, true), nil, dir)
			if r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.stderr)
			}
			after := rimgSnapshot(t, dir)
			want := map[string]string{}
			for name, body := range before {
				want[name] = body
			}
			for _, arch := range []string{"amd64", "arm64"} {
				want["praxium-image_"+version+"_linux_"+arch+".tar"] = "image of praxium:" + version + "-" + arch
			}
			sums := strings.Split(strings.TrimSuffix(before["SHA256SUMS"], "\n"), "\n")
			for name, body := range want {
				if strings.HasPrefix(name, "praxium-image_") {
					sums = append(sums, fmt.Sprintf("%x  %s", sha256.Sum256([]byte(body)), name))
				}
			}
			sort.Slice(sums, func(i, j int) bool { return sums[i][66:] < sums[j][66:] })
			want["SHA256SUMS"] = strings.Join(sums, "\n") + "\n"
			if fmt.Sprintf("%q", want) != fmt.Sprintf("%q", after) {
				t.Errorf("the folder is not as wanted:\nwant %q\ngot  %q", want, after)
			}
			check := exec.Command(kmfsProgram(t, "sha256sum"), "-c", "SHA256SUMS")
			check.Dir = dir
			if out, err := check.CombinedOutput(); err != nil {
				t.Errorf("sha256sum -c does not pass over the folder: %v\n%s", err, out)
			}
			if info, err := os.Stat(filepath.Join(dir, "SHA256SUMS")); err != nil || info.Mode().Perm() != 0o644 {
				t.Errorf("SHA256SUMS is not a plain readable file: %v %v", info, err)
			}
			rimgNothingLeft(t, r)
		})
	}
}

// TestRimgScriptRunsOnlyTheAmd64ImageAndSavesBothByName: the stand-in is asked, in this order, to build the amd64 image under
// its own name, save it to the file of the release, run it with no network and ask its version, build the arm64 image and
// save it; the arm64 image is never run.
//
// [REQ-734]
func TestRimgScriptRunsOnlyTheAmd64ImageAndSavesBothByName(t *testing.T) {
	dir := rimgRelease(t, rimgVersion)
	r := rimgExec(t, rimgTools(t, true), nil, dir)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	var order []string
	for _, line := range strings.Split(r.log, "\n") {
		switch {
		case strings.HasPrefix(line, "build ") && strings.Contains(line, "--tag praxium:1.2.3-amd64 "):
			order = append(order, "build amd64")
		case strings.HasPrefix(line, "save ") && strings.HasSuffix(line, " praxium:1.2.3-amd64"):
			order = append(order, "save amd64")
		case strings.HasPrefix(line, "run "):
			order = append(order, line)
		case strings.HasPrefix(line, "build ") && strings.Contains(line, "--tag praxium:1.2.3-arm64 "):
			order = append(order, "build arm64")
		case strings.HasPrefix(line, "save ") && strings.HasSuffix(line, " praxium:1.2.3-arm64"):
			order = append(order, "save arm64")
		}
	}
	want := "build amd64|save amd64|run --rm --network none praxium:1.2.3-amd64 version|build arm64|save arm64"
	if got := strings.Join(order, "|"); got != want {
		t.Errorf("the calls were\n%s\nwant\n%s", got, want)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		save := "--output " + filepath.Join(dir, "praxium-image_1.2.3_linux_"+arch+".tar") + " praxium:1.2.3-" + arch
		if !strings.Contains(r.log, save) {
			t.Errorf("the log lacks %q:\n%s", save, r.log)
		}
	}
	if !strings.Contains(r.stdout, "the amd64 image reports praxium 1.2.3") || !strings.Contains(r.stdout, "the arm64 image is built and not run") {
		t.Errorf("the output does not say what was checked:\n%s", r.stdout)
	}
}

type rimgRefusal struct {
	name   string
	setup  func(t *testing.T, dir string)
	noTool bool
	env    []string
	want   string
	builds int // how many images the stand-in was asked to build before the script ended
}

func rimgDrop(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func rimgPut(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func rimgRename(t *testing.T, dir, from, to string) {
	t.Helper()
	if err := os.Rename(filepath.Join(dir, from), filepath.Join(dir, to)); err != nil {
		t.Fatal(err)
	}
	rimgResum(t, dir)
}

// rimgSumLine appends a line to SHA256SUMS.
func rimgSumLine(t *testing.T, dir, line string) {
	t.Helper()
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	rimgPut(t, dir, "SHA256SUMS", string(sums)+line+"\n")
}

// rimgOtherProgram remakes the amd64 archive so that its program reports another version than the name of the archive.
func rimgOtherProgram(t *testing.T, dir string) {
	t.Helper()
	base := "praxium_" + rimgVersion + "_linux_amd64"
	kmfsArchive(t, dir, base+".tar.gz", rimgMembers(base, "1.2.4"))
	rimgResum(t, dir)
}

// rimgWrongSum puts a digest that is not the archive's in SHA256SUMS.
func rimgWrongSum(t *testing.T, dir, name string) {
	t.Helper()
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(string(sums), "\n"), "\n") {
		if strings.HasSuffix(line, "  "+name) {
			line = strings.Repeat("0", 64) + "  " + name
		}
		lines = append(lines, line)
	}
	rimgPut(t, dir, "SHA256SUMS", strings.Join(lines, "\n")+"\n")
}

func rimgRefusals() []rimgRefusal {
	amd64, arm64 := "praxium_1.2.3_linux_amd64.tar.gz", "praxium_1.2.3_linux_arm64.tar.gz"
	amd64Image, arm64Image := "praxium-image_1.2.3_linux_amd64.tar", "praxium-image_1.2.3_linux_arm64.tar"
	digest := strings.Repeat("a", 64)
	return []rimgRefusal{
		{name: "no archive for linux amd64", setup: func(t *testing.T, d string) { rimgDrop(t, d, amd64); rimgResum(t, d) }, want: "linux_amd64.tar.gz (it holds 0)"},
		{name: "no archive for linux arm64", setup: func(t *testing.T, d string) { rimgDrop(t, d, arm64); rimgResum(t, d) }, want: "linux_arm64.tar.gz (it holds 0)"},
		{name: "archives of other systems only", setup: func(t *testing.T, d string) { rimgDrop(t, d, amd64, arm64); rimgResum(t, d) }, want: "linux_amd64.tar.gz (it holds 0)"},
		{name: "a second archive for linux amd64", setup: func(t *testing.T, d string) {
			rimgPut(t, d, "praxium_1.2.4_linux_amd64.tar.gz", "other")
			rimgResum(t, d)
		}, want: "linux_amd64.tar.gz (it holds 2)"},
		{name: "archives of two versions", setup: func(t *testing.T, d string) { rimgRename(t, d, arm64, "praxium_1.2.4_linux_arm64.tar.gz") }, want: "of two versions: 1.2.3 (amd64) and 1.2.4 (arm64)"},
		{name: "an amd64 archive with no version in its name", setup: func(t *testing.T, d string) { rimgRename(t, d, amd64, "praxium__linux_amd64.tar.gz") }, want: "has no version in its name"},
		{name: "an arm64 archive with no version in its name", setup: func(t *testing.T, d string) { rimgRename(t, d, arm64, "praxium__linux_arm64.tar.gz") }, want: "has no version in its name"},
		{name: "a version that is not semantic", setup: func(t *testing.T, d string) {
			rimgRename(t, d, amd64, "praxium_one_linux_amd64.tar.gz")
			rimgRename(t, d, arm64, "praxium_one_linux_arm64.tar.gz")
		}, want: "not semantic versioning"},
		{name: "no SHA256SUMS", setup: func(t *testing.T, d string) { rimgDrop(t, d, "SHA256SUMS") }, want: "has no SHA256SUMS"},
		{name: "an amd64 image file that is there", setup: func(t *testing.T, d string) { rimgPut(t, d, amd64Image, "old") }, want: amd64Image + " is there already"},
		{name: "an arm64 image file that is there", setup: func(t *testing.T, d string) { rimgPut(t, d, arm64Image, "old") }, want: arm64Image + " is there already"},
		{name: "a link in the place of an image file", setup: func(t *testing.T, d string) {
			if err := os.Symlink("nowhere", filepath.Join(d, arm64Image)); err != nil {
				t.Fatal(err)
			}
		}, want: arm64Image + " is there already"},
		{name: "SHA256SUMS that lists the amd64 image", setup: func(t *testing.T, d string) { rimgSumLine(t, d, digest+"  "+amd64Image) }, want: "lists " + amd64Image + " already"},
		{name: "SHA256SUMS that lists the arm64 image as binary", setup: func(t *testing.T, d string) { rimgSumLine(t, d, digest+" *"+arm64Image) }, want: "lists " + arm64Image + " already"},
		{name: "no podman", noTool: true, want: "podman does not work here"},
		{name: "a podman that does not answer", env: []string{"RIMG_INFO_FAIL=1"}, want: "podman does not work here"},
		{name: "an archive that is not what SHA256SUMS says", setup: func(t *testing.T, d string) { rimgWrongSum(t, d, arm64) }, want: "failed for " + arm64, builds: 1},
		{name: "a build of the amd64 image that fails", env: []string{"RIMG_BUILD_FAIL=amd64"}, want: "failed for " + amd64, builds: 1},
		{name: "a build of the arm64 image that fails", env: []string{"RIMG_BUILD_FAIL=arm64"}, want: "failed for " + arm64, builds: 2},
		{name: "a save of the arm64 image that fails with some of the file written", env: []string{"RIMG_SAVE_FAIL=-arm64"}, want: "failed for " + arm64, builds: 2},
		{name: "a save that writes nothing", env: []string{"RIMG_SAVE_EMPTY=-amd64"}, want: "saved no image to", builds: 1},
		{name: "an amd64 image that does not run", env: []string{"RIMG_RUN_FAIL=1"}, want: "the amd64 image does not run", builds: 1},
		{name: "an amd64 image that reports nothing", env: []string{"RIMG_RUN_OUT="}, want: "reports '', not 'praxium 1.2.3'", builds: 1},
		{name: "an amd64 image of a program that reports another version", setup: rimgOtherProgram, want: "reports 'praxium 1.2.4', not 'praxium 1.2.3'", builds: 1},
		{name: "a version that only starts the same", env: []string{"RIMG_RUN_OUT=praxium 1.2.30\nweb ui:  included\n"}, want: "reports 'praxium 1.2.30', not", builds: 1},
		{name: "a version that matches only as a pattern", env: []string{"RIMG_RUN_OUT=praxium 1x2x3\n"}, want: "reports 'praxium 1x2x3', not", builds: 1},
	}
}

// TestRimgScriptRefusesAndLeavesTheFolderAsItWas: no podman or one that does not answer, a platform with no archive or with
// two, archives of two versions, a file or a line of the image's name that is there already, no SHA256SUMS, a build or a save
// that fails, an empty image file, an image that does not run or reports another version: each ends the script with 1 and
// a message that says why. What it made is removed and SHA256SUMS is as it was, so the folder is as it was found, and
// the arm64 image is never run. The checks that need nothing built stop before anything is built.
//
// [REQ-734]
func TestRimgScriptRefusesAndLeavesTheFolderAsItWas(t *testing.T) {
	for _, c := range rimgRefusals() {
		t.Run(c.name, func(t *testing.T) {
			dir := rimgRelease(t, rimgVersion)
			if c.setup != nil {
				c.setup(t, dir)
			}
			before := rimgSnapshot(t, dir)
			r := rimgExec(t, rimgTools(t, !c.noTool), c.env, dir)
			if r.code != 1 || !strings.Contains(r.stderr, c.want) {
				t.Errorf("exit %d, stderr %q; want exit 1 with %q", r.code, r.stderr, c.want)
			}
			if got := len(rimgCalls(r, "build")); got != c.builds {
				t.Errorf("the stand-in was asked to build %d images, want %d:\n%s", got, c.builds, r.log)
			}
			for _, run := range rimgCalls(r, "run") {
				if strings.Contains(run, "arm64") {
					t.Errorf("the arm64 image was run: %s", run)
				}
			}
			if after := rimgSnapshot(t, dir); fmt.Sprintf("%q", before) != fmt.Sprintf("%q", after) {
				t.Errorf("the folder was changed:\nbefore %q\nafter  %q", before, after)
			}
			rimgNothingLeft(t, r)
		})
	}
}

// TestRimgScriptCommandLine: no folder or two folders or an option it does not know is a wrong command line (2); a folder
// that is not one is a failure (1); --help says what it does and how it ends.
//
// [REQ-734]
func TestRimgScriptCommandLine(t *testing.T) {
	dir := rimgRelease(t, rimgVersion)
	cases := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"no folder", nil, 2, "the folder of the release files is required"},
		{"two folders", []string{dir, dir}, 2, "only one folder is expected"},
		{"an option it does not know", []string{"--push", dir}, 2, "unknown argument: --push"},
		{"a folder that is not there", []string{filepath.Join(dir, "nowhere")}, 1, "is not a folder"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := rimgExec(t, rimgTools(t, true), nil, c.args...)
			if r.code != c.code || !strings.Contains(r.stderr, c.want) {
				t.Errorf("exit %d, stderr %q; want exit %d with %q", r.code, r.stderr, c.code, c.want)
			}
			if len(rimgCalls(r, "build")) != 0 {
				t.Errorf("an image was built:\n%s", r.log)
			}
		})
	}
	r := rimgExec(t, rimgTools(t, false), nil, "--help")
	if r.code != 0 || !strings.Contains(r.stdout, "podman run --rm --network none") || !strings.Contains(r.stdout, "Exit codes") {
		t.Errorf("--help: exit %d\n%s", r.code, r.stdout)
	}
}
