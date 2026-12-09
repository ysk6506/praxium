package contract

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Version is the version number of the contract (info.version of the document, semantic versioning): the major number is the one the lifetime
// of the old names of the API counts in (REQ-262, ADR-0028).
type Version struct {
	Major, Minor, Patch int
	// Pre is the pre-release part ("alpha.1"), empty for a release.
	Pre string
}

// String writes the version as the document does.
func (v Version) String() string {
	s := strconv.Itoa(v.Major) + "." + strconv.Itoa(v.Minor) + "." + strconv.Itoa(v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// ParseVersion reads major.minor.patch with an optional -pre-release part.
func ParseVersion(text string) (Version, error) {
	core, pre, _ := strings.Cut(text, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Version{}, kernel.Errorf(kernel.CodeInvalidValue, "%q is not a version of the form major.minor.patch", text)
	}
	var n [3]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || strconv.Itoa(v) != p {
			return Version{}, kernel.Errorf(kernel.CodeInvalidValue, "%q is not a version of the form major.minor.patch", text)
		}
		n[i] = v
	}
	return Version{Major: n[0], Minor: n[1], Patch: n[2], Pre: pre}, nil
}

// CurrentVersion is the version of the contract the program holds.
func CurrentVersion() (Version, error) {
	var doc struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := json.Unmarshal(OpenAPI(), &doc); err != nil {
		return Version{}, kernel.Wrap(kernel.CodeInternal, err, "the contract does not parse")
	}
	return ParseVersion(doc.Info.Version)
}

// AliasEnd is the first major version that no longer takes an old name that came into the API in the major version introduced: an old name
// is taken for one major version and refused in the next (REQ-262). Each old name of the contract states this version as its end.
func AliasEnd(introduced int) int { return introduced + 1 }

// AliasAccepted says whether an old name that came into the API in the major version introduced is taken by the contract of the major
// version current.
func AliasAccepted(introduced, current int) bool {
	return current >= introduced && current < AliasEnd(introduced)
}
