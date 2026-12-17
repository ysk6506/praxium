package httpapi

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// The upload of a file of a file source (ADR-0254 decision 5): a file sent to the server lands in its input folder under the name the definition of the dataset
// gives, which is what dropping the file in the folder does. A definition names its files and a caller names a dataset, so the caller cannot name a path.

// UploadMaxBytes is the most a file may have (the file limit of the design, 20 MB).
const UploadMaxBytes = 20 << 20

// uploadSlack is what a multipart body may be larger than its file: the boundaries and the headers of the parts.
const uploadSlack = 1 << 20

// SourceUploads is the part of the server that holds the input folder.
type SourceUploads interface {
	// Stage reads the file into the folder under a temporary name, checks that it has the form the dataset reads, and gives what it has seen. Nothing the
	// definitions can name has changed until Commit. dataset may be empty for a source with one file.
	Stage(ctx context.Context, in UploadInput) (UploadStage, error)
	// Files lists the files the datasets of the source name, with what the folder holds of each.
	Files(ctx context.Context, source string) ([]UploadFile, error)
}

// UploadInput is a file to be put into the input folder.
type UploadInput struct {
	Source  string
	Dataset string
	// Body is the file; at most Max bytes are read, and more is an *UploadTooLarge.
	Body io.Reader
	Max  int64
}

// UploadStage is a file that waits to be put in place.
type UploadStage interface {
	// Result is what the file is.
	Result() UploadFile
	// Commit puts the file in place of the one the name had and says whether there was one.
	Commit() (replaced bool, err error)
	// Abort throws the file away; it is called when Commit is not.
	Abort()
}

// UploadFile is a file of the input folder as the source names it.
type UploadFile struct {
	Dataset    string
	Name       string
	Size       int64
	SHA256     string
	Format     string
	Present    bool
	ModifiedAt time.Time
}

// UploadTooLarge is the refusal of a file over the limit.
type UploadTooLarge struct{ Max int64 }

func (e *UploadTooLarge) Error() string { return "the file is larger than the limit" }

// UploadFormat is the refusal of a file that is not in the form the dataset reads.
type UploadFormat struct{ Expected, Reason string }

func (e *UploadFormat) Error() string {
	return "the file is not in the form the dataset reads: " + e.Reason
}

// Fix says what to send instead: the form the dataset reads, in words of the file and not of the request.
func (e *UploadFormat) Fix() string {
	switch e.Expected {
	case "xlsx":
		return "Send the workbook itself, a file saved as .xlsx, in the file part. A file saved as another form (a CSV, a renamed text file) is not read as a workbook."
	case "json_lines":
		return "Send a text file in UTF-8 with one JSON object on each line, starting with a line that begins with {, and no NUL bytes in it."
	default:
		return "Send a text file in UTF-8 whose first line holds the column names, and no NUL bytes in it. If the file is a workbook, save it as CSV first."
	}
}

// uploaders are the roles that may put a file in: the roles of the ability upload_files.
var uploaders = []string{"editor", "operator"}

func uploadRoutes() []routeSpec {
	return []routeSpec{
		post("/v1/sources/{source_id}/uploads", uploaders, (*call).uploadFile),
		get("/v1/sources/{source_id}/uploads", reader, (*call).listUploads),
	}
}

func (c *call) uploadService() (SourceUploads, bool) {
	if c.s.uploads == nil {
		c.featureOff(featureUploads)
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.uploads, true
}

var featureUploads = feature{"source_uploads", "-source-inbox", "postgres"}

// isUploadPost says whether the request is the upload of a file: POST /v1/sources/{source_id}/uploads.
func isUploadPost(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	return len(parts) == 4 && parts[0] == "v1" && parts[1] == "sources" && parts[3] == "uploads"
}

func multipartBody(contentType string) bool {
	media, _, err := mime.ParseMediaType(contentType)
	return err == nil && media == "multipart/form-data"
}

// stageUpload reads the parts of the body until the file has been staged: the dataset may come before it, in a part or in the query. It answers the problem itself.
func (c *call) stageUpload(svc SourceUploads, mr *multipart.Reader, source string) (UploadStage, string, bool) {
	dataset := c.r.URL.Query().Get("dataset")
	for {
		part, err := mr.NextPart()
		if err != nil {
			c.uploadReadFailed(err)
			return nil, dataset, false
		}
		switch part.FormName() {
		case "dataset":
			raw, _ := io.ReadAll(io.LimitReader(part, 256))
			dataset = strings.TrimSpace(string(raw))
		case "file":
			stage, err := svc.Stage(c.r.Context(), UploadInput{Source: source, Dataset: dataset, Body: part, Max: UploadMaxBytes})
			if err != nil {
				c.uploadFailed(err, source, dataset)
				return nil, dataset, false
			}
			return stage, dataset, true
		}
	}
}

// uploadFile serves POST /v1/sources/{source_id}/uploads: multipart/form-data with the part file, and the part dataset (or the query dataset) unless the source has one file.
func (c *call) uploadFile() {
	svc, ok := c.uploadService()
	if !ok {
		return
	}
	source := c.r.PathValue("source_id")
	if !c.newSight().source(source) {
		c.notFound("source", source)
		return
	}
	if !c.s.authz.Decide(c.subject, access.AbilityUploadFiles, access.Target{Kind: "source", ID: source}).Allowed {
		c.failRole(access.AbilityUploadFiles, "upload a file of a source", nil)
		return
	}
	if !multipartBody(c.r.Header.Get("Content-Type")) {
		c.fail("invalid_input.unsupported_media_type", mediaParams(c.r))
		return
	}
	mr, err := c.r.MultipartReader()
	if err != nil {
		c.fail("invalid_input.field", map[string]any{"message": "the body is not multipart/form-data"})
		return
	}
	stage, dataset, ok := c.stageUpload(svc, mr, source)
	if !ok {
		return
	}
	res := stage.Result()
	if !c.claimUpload(source, res) {
		stage.Abort()
		return
	}
	replaced, err := stage.Commit()
	if err != nil {
		stage.Abort()
		c.uploadFailed(err, source, dataset)
		return
	}
	c.audit("source_file_uploaded", "source_id", source, "dataset", res.Dataset, "size", res.Size, "sha256", res.SHA256, "replaced", replaced)
	c.w.Header().Set("Location", "/v1/sources/"+source+"/uploads")
	c.created(map[string]any{"source_id": source, "dataset": res.Dataset, "name": res.Name, "size": res.Size, "sha256": res.SHA256, "format": res.Format, "replaced": replaced})
}

// claimUpload keeps the Idempotency-Key for the file that was read: the same key with the same file is the same upload. It says false when it answered.
func (c *call) claimUpload(source string, f UploadFile) bool {
	key := c.r.Header.Get("Idempotency-Key")
	id := idemKeyOf(c.subject.ID, c.r.Method, c.r.URL.Path, key)
	hash := source + "\x00" + f.Dataset + "\x00" + f.SHA256
	if e := c.s.idem.begin(id, hash); e != nil {
		c.replay(e, hash)
		return false
	}
	c.idem = &idemSlot{cache: c.s.idem, key: id}
	return true
}

func (c *call) uploadReadFailed(err error) {
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		c.fail("invalid_input.body_too_large", map[string]any{"max_bytes": UploadMaxBytes})
	case errors.Is(err, io.EOF):
		c.fail("invalid_input.field", nil, field("/file", "invalid_input.field_required", map[string]any{}))
	default:
		c.fail("invalid_input.field", map[string]any{"message": "the body is not multipart/form-data"})
	}
}

// uploadFailed answers an error of the folder.
func (c *call) uploadFailed(err error, source, dataset string) {
	var big *UploadTooLarge
	var form *UploadFormat
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &big), errors.As(err, &tooBig):
		c.fail("invalid_input.body_too_large", map[string]any{"max_bytes": UploadMaxBytes})
	case errors.As(err, &form):
		c.fail("invalid_input.unsupported_media_type", map[string]any{"content_type": c.r.Header.Get("Content-Type"), "message": form.Error(), "expected": form.Expected, "fix": form.Fix()})
	case errors.Is(err, multipart.ErrMessageTooLarge):
		c.fail("invalid_input.body_too_large", map[string]any{"max_bytes": UploadMaxBytes})
	default:
		c.graphError(err, "source", source)
	}
}

// listUploads serves GET /v1/sources/{source_id}/uploads: the files the datasets name and whether the folder holds each.
func (c *call) listUploads() {
	svc, ok := c.uploadService()
	if !ok {
		return
	}
	source := c.r.PathValue("source_id")
	if !c.newSight().source(source) {
		c.notFound("source", source)
		return
	}
	files, err := svc.Files(c.r.Context(), source)
	if err != nil {
		c.uploadFailed(err, source, "")
		return
	}
	def := &listDef{sorts: []string{"dataset"}, defSort: []string{"dataset"}, filters: map[string][]string{"dataset": opsText}}
	for _, f := range files {
		view := map[string]any{"dataset": f.Dataset, "name": f.Name, "present": f.Present, "size": nil, "modified_at": nil}
		if f.Present {
			view["size"], view["modified_at"] = f.Size, f.ModifiedAt.UTC().Format(time.RFC3339)
		}
		def.rows = append(def.rows, row{id: f.Dataset, out: view, vals: map[string]any{"dataset": f.Dataset}})
	}
	c.serveList(finishFields(def, "dataset", "name", "present", "size", "modified_at"), "uploads", bodyETag, nil)
}
