package pgschema

import (
	"cmp"
	"embed"
	"encoding/json"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The released versions this build knows (ADR-0142 decisions 21 and 22, ADR-0164). Every release adds a record of itself under
// testdata/released: its name, the numbers of the formats of its files and storage, and the manifest of its standard model. The
// build holds the records, so a server tells the standard model a row of the record of the definitions of a KG was written with:
// its own, one of a release before it (the server is ahead), or one it does not know (a newer build wrote it, and the server is
// behind). The test of the standard model holds that the standard model now is an addition to the standard model of every release.

//go:embed testdata/released/*.json
var releasedFiles embed.FS

// releasedDir is the folder of the records in the files the build holds.
const releasedDir = "testdata/released"

// CodeReleaseInvalid is a record of a release that cannot be read.
const CodeReleaseInvalid kernel.Code = "pgschema_release_invalid"

// Release is the record of one released version.
type Release struct {
	// Version is the name of the release: the version the program shows (the tag without its v). "0" is the record of the standard
	// model before the first release that kept one.
	Version string `json:"version"`
	// Formats are the numbers of the formats of the files and the storage of the release, by their names. The program that makes the
	// record names them; this unit does not read them.
	Formats map[string]int `json:"formats"`
	// Numbers are the numbers of the release that do not decide whether a build can be taken back to it, but what the first start or the first run does:
	// the computation rules and the number of the migrations (ADR-0214). A record that has none (an older one) says nothing of them.
	Numbers map[string]int `json:"numbers,omitempty"`
	// Standard is the manifest of the standard model of the release with its default search set, for no KG (the number 0).
	Standard Manifest `json:"standard"`
}

// StandardHash is the hash of the standard model of the release: the hash of its registry.
func (r Release) StandardHash() (kernel.Hash, error) {
	h, err := kernel.ParseHash(r.Standard.RegistryHash)
	if err != nil {
		return kernel.Hash{}, kernel.Wrap(CodeReleaseInvalid, err, "the record of the release "+r.Version+" has no hash of its standard model")
	}
	return h, nil
}

// Releases are the records this build holds, in the order of their versions.
func Releases() ([]Release, error) { return readReleases(releasedFiles, releasedDir) }

// readReleases reads the records of a folder: one JSON file a release, named by its version.
func readReleases(fsys fs.FS, dir string) ([]Release, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, kernel.Wrap(CodeReleaseInvalid, err, "cannot list the records of the releases")
	}
	out := make([]Release, 0, len(entries))
	for _, e := range entries {
		raw, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, kernel.Wrap(CodeReleaseInvalid, err, "cannot read the record of a release")
		}
		r, err := ParseRelease(raw)
		if err != nil {
			return nil, err
		}
		if r.Version+".json" != e.Name() {
			return nil, kernel.Errorf(CodeReleaseInvalid, "the record %s names the version %q: a record is named by its version", e.Name(), r.Version)
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return CompareVersions(out[i].Version, out[j].Version) < 0 })
	return out, nil
}

// ParseRelease reads one record: its version, a hash of its standard model and the manifest's types are needed.
func ParseRelease(raw []byte) (Release, error) {
	var r Release
	if err := json.Unmarshal(raw, &r); err != nil {
		return Release{}, kernel.Wrap(CodeReleaseInvalid, err, "the record of a release is not valid JSON")
	}
	if r.Version == "" || strings.ContainsAny(r.Version, "/\\ ") || len(r.Standard.Types) == 0 {
		return Release{}, kernel.Errorf(CodeReleaseInvalid, "the record of a release needs a version and the manifest of its standard model")
	}
	if _, err := r.StandardHash(); err != nil {
		return Release{}, err
	}
	return r, nil
}

// StandardManifest is the manifest of the standard model of this build as a record keeps it: with the default search set, for no KG.
func StandardManifest() (Manifest, error) {
	reg, err := model.LoadStandard()
	var search SearchSet
	if err == nil {
		search, err = DefaultSearchSet(reg)
	}
	if err != nil {
		return Manifest{}, err
	}
	return ManifestOf(reg, search, 0)
}

// AdditiveSince is nil when now is an addition to the standard model of every release (ADR-0142 decision 22): Diff from each to now
// adds and takes nothing away. Otherwise it is CodeNotAdditive with the release and what it would lose.
func AdditiveSince(releases []Release, now Manifest) error {
	for _, r := range releases {
		if _, err := Diff(r.Standard, now); err != nil {
			return kernel.Wrap(CodeNotAdditive, err, "the standard model is not an addition to the one of the release "+r.Version)
		}
	}
	return nil
}

// CompareVersions orders two versions of the semantic versioning (1.2.3, 1.2.3-alpha.1): the numbers of the core first, a missing
// number as 0, then a version without a pre-release after one with it, then the identifiers of the pre-release (a number before a
// word, numbers by value). It is -1, 0 or 1.
func CompareVersions(a, b string) int {
	coreA, preA, _ := strings.Cut(a, "-")
	coreB, preB, _ := strings.Cut(b, "-")
	if c := compareIdents(strings.Split(coreA, "."), strings.Split(coreB, "."), true); c != 0 {
		return c
	}
	switch {
	case preA == preB:
		return 0
	case preA == "":
		return 1
	case preB == "":
		return -1
	}
	return compareIdents(strings.Split(preA, "."), strings.Split(preB, "."), false)
}

// compareIdents compares two lists of identifiers; core pads the shorter one with zeros.
func compareIdents(a, b []string, core bool) int {
	for i := 0; i < max(len(a), len(b)); i++ {
		x, y := "0", "0"
		if i < len(a) {
			x = a[i]
		} else if !core {
			return -1
		}
		if i < len(b) {
			y = b[i]
		} else if !core {
			return 1
		}
		if c := compareIdent(x, y); c != 0 {
			return c
		}
	}
	return 0
}

// compareIdent compares one identifier: numbers by value and before words, words by their bytes.
func compareIdent(x, y string) int {
	nx, errX := strconv.ParseUint(x, 10, 64)
	ny, errY := strconv.ParseUint(y, 10, 64)
	switch {
	case errX == nil && errY == nil:
		return cmp.Compare(nx, ny)
	case errX == nil:
		return -1
	case errY == nil:
		return 1
	}
	return strings.Compare(x, y)
}
