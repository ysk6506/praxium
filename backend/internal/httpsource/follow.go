package httpsource

import (
	"net/url"
	"path"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The address a step follows (ADR-0239): a value that an earlier step took from a record, which is a whole address. The source gives it, so
// it is not trusted: it has to be of the origin of base_url (another host is never read, whatever the setting), under the path of base_url
// unless connection.follow_scope is origin, and has no user information, no fragment, no step that goes up and no encoded slash or dot. The
// same rule holds for the next address of a pagination (egress.ResolveSameOrigin).

// maxFollowBytes is the longest address a step follows.
const maxFollowBytes = 8 << 10

// followVar is the name of the value the follow of a request is made of: {from.<name>}.
func followVar(follow string) string {
	names, ok := ingest.ParentVars(follow)
	if !ok || len(names) != 1 {
		return ""
	}
	return names[0]
}

// followURL is the address to send a request to for a value, and why it may not be sent when it may not.
func (rn *run) followURL(ref string) (*url.URL, string) {
	if ref == "" || len(ref) > maxFollowBytes {
		return nil, "the address is empty or longer than 8 KiB"
	}
	low := strings.ToLower(ref)
	for _, bad := range []string{"%2f", "%2e", "%5c"} {
		if strings.Contains(low, bad) {
			return nil, "the address has an encoded slash, dot or backslash"
		}
	}
	u, err := egress.ResolveSameOrigin(rn.origin, ref)
	if err != nil {
		return nil, "the address is not of the server of base_url (a link to another server is never followed)"
	}
	if reason := rn.followPathProblem(u.Path); reason != "" {
		return nil, reason
	}
	return u, ""
}

// followPathProblem says why a path may not be followed: it is not clean, or it is not under the path of base_url where that is the scope.
func (rn *run) followPathProblem(p string) string {
	clean := path.Clean("/" + p)
	if strings.HasSuffix(p, "/") && clean != "/" {
		clean += "/"
	}
	if clean != p {
		return "the address has a . or .. step or an empty step"
	}
	base := strings.TrimRight(rn.set.basePath, "/")
	if rn.set.followScope != ingest.FollowOrigin && base != "" && p != base && !strings.HasPrefix(p, base+"/") {
		return "the address is not under the path of base_url (connection.follow_scope: origin allows any path of the same server)"
	}
	return ""
}

// followValid says whether a value may be followed as it is.
func (rn *run) followValid(text string) bool {
	_, reason := rn.followURL(text)
	return reason == ""
}

// followPlan is the address of a request that follows the value of its unit, with the query of the definition and of the pagination put on
// top of the query the source gave.
func (rn *run) followPlan(req *ingest.Request, p *params) (*url.URL, error) {
	u, reason := rn.followURL(rn.unit.text(followVar(req.Follow)))
	if reason != "" {
		return nil, &limitError{"a value to follow is not an address that may be followed: " + reason}
	}
	q := u.Query()
	for k, v := range p.query {
		q[k] = v
	}
	u.RawQuery = q.Encode()
	return u, nil
}
