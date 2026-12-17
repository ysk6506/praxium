package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

// What an answer to a call that is not taken says so that the caller can mend it (ADR-0254): the media type a route takes, the length of the key, the roles that approve.

// [REQ-1895]
// An upload sent in a media type the route does not take is told the media type it takes and how to send the file.
func TestAnUploadInAnotherMediaTypeIsToldToSendMultipart(t *testing.T) {
	h := newSampleHarness(t, access.RoleOperator)
	r := h.send(sample{method: http.MethodPost, target: "/v1/sources/src_files/uploads", body: "not a file"}, true, "Content-Type", "text/plain")
	p := r.problem(t)
	if r.status != http.StatusUnsupportedMediaType || p["code"] != "invalid_input.unsupported_media_type" || !strings.Contains(p["fix"].(string), "multipart/form-data") || !strings.Contains(p["detail"].(string), "multipart/form-data") {
		t.Errorf("an upload as text: %d %s", r.status, r.body)
	}
}

// [REQ-1521]
// A key that is too short is told the least it may have and how many characters it has.
func TestAShortIdempotencyKeyIsToldTheLeastItMayHave(t *testing.T) {
	h := newSampleHarness(t, access.RoleAdmin)
	r := h.send(sample{method: http.MethodPost, target: "/v1/users", body: `{}`}, true, "Idempotency-Key", "short")
	p := r.problem(t)
	if r.status != http.StatusBadRequest || !strings.Contains(p["detail"].(string), "too short (min 8 characters, and it has 5)") || p["fix"] == nil {
		t.Errorf("a key of 5 characters: %d %s", r.status, r.body)
	}
}

// [REQ-1895]
// A file that is not in the form the dataset reads is told what to send in words of the file: no word about the media type of the request.
func TestAFileInTheWrongFormIsToldWhatFileToSend(t *testing.T) {
	for _, expected := range []string{"csv", "json_lines", "xlsx"} {
		fix := (&httpapi.UploadFormat{Expected: expected, Reason: "x"}).Fix()
		if fix == "" || strings.Contains(fix, "application/json") || strings.Contains(fix, "body as") {
			t.Errorf("%s: the fix names the request and not the file: %q", expected, fix)
		}
	}
}
