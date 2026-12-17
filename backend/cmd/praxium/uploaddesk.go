package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The upload of a file into the input folder of a server (ADR-0254 decision 5). The file is written under a name that starts with a dot, which no definition can name and the
// listing of the folder leaves out, checked there, and moved to the name of the dataset's file in one step: a run that reads the file sees the old one or the new one, never half.

type uploadDesk struct {
	ops   *sourceOps
	inbox *inboxFolder
}

var _ httpapi.SourceUploads = (*uploadDesk)(nil)

func newUploadDesk(ops *sourceOps, inbox *inboxFolder) *uploadDesk {
	if inbox == nil {
		return nil
	}
	return &uploadDesk{ops: ops, inbox: inbox}
}

// fileDataset finds the dataset of a file source and the name of its file; dataset may be empty for a source with one file.
func (u *uploadDesk) fileDataset(ctx context.Context, source, dataset string) (ingest.Dataset, string, error) {
	src, _, err := u.ops.definition(ctx, httpapi.SourceOpInput{SourceID: source})
	if err != nil {
		return ingest.Dataset{}, "", err
	}
	if src.Adapter != ingest.AdapterFile || src.Connection == nil {
		return ingest.Dataset{}, "", kernel.Errorf(kernel.CodeConflict, "the source %s is not a file source, so it has no file to upload", source)
	}
	var found []ingest.Dataset
	for _, ds := range src.Datasets {
		if _, named := src.Connection.Files[ds.ID]; named && (dataset == "" || ds.ID == dataset) {
			found = append(found, ds)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], src.Connection.Files[found[0].ID], nil
	case dataset != "":
		return ingest.Dataset{}, "", kernel.Errorf(kernel.CodeInvalidValue, "the source %s has no file for dataset %s: name a dataset of connection.files", source, dataset)
	case len(found) == 0:
		return ingest.Dataset{}, "", kernel.Errorf(kernel.CodeConflict, "the source %s names no file for any dataset (connection.files)", source)
	}
	return ingest.Dataset{}, "", kernel.Errorf(kernel.CodeInvalidValue, "the source %s has several files: name the dataset", source)
}

// Stage implements httpapi.SourceUploads.
func (u *uploadDesk) Stage(ctx context.Context, in httpapi.UploadInput) (httpapi.UploadStage, error) {
	ds, name, err := u.fileDataset(ctx, in.Source, in.Dataset)
	if err != nil {
		return nil, err
	}
	if reason := ingest.FileNameProblem(name); reason != "" {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the file name of dataset %s %s", ds.ID, reason)
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "cannot name a temporary file")
	}
	tmp := ".upload-" + hex.EncodeToString(raw[:])
	f, err := u.inbox.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "cannot write in the input folder")
	}
	st := &stagedFile{u: u, tmp: tmp, name: name, res: httpapi.UploadFile{Dataset: ds.ID, Name: name}}
	fail := func(err error) (httpapi.UploadStage, error) {
		_ = f.Close()
		st.Abort()
		return nil, err
	}
	sum := sha256.New()
	br := bufio.NewReaderSize(io.LimitReader(in.Body, in.Max+1), 64<<10)
	head, _ := br.Peek(4096)
	format, ferr := checkFormat(ds.Parser, head)
	if ferr != nil {
		return fail(ferr)
	}
	n, err := io.Copy(io.MultiWriter(f, sum), br)
	if err != nil {
		return fail(err)
	}
	if n > in.Max {
		return fail(&httpapi.UploadTooLarge{Max: in.Max})
	}
	if err := f.Close(); err != nil {
		return fail(kernel.Wrap(kernel.CodeInternal, err, "cannot write in the input folder"))
	}
	st.res.Size, st.res.SHA256, st.res.Format = n, hex.EncodeToString(sum.Sum(nil)), format
	return st, nil
}

// checkFormat looks at the start of the file for the form the parser of the dataset reads. It judges the form, not the rows: the rows are judged by a trial or a run.
func checkFormat(parser string, head []byte) (string, error) {
	head = bytes.TrimPrefix(head, []byte("\xef\xbb\xbf"))
	switch parser {
	case ingest.ParserXLSX:
		if !bytes.HasPrefix(head, []byte("PK\x03\x04")) {
			return "", &httpapi.UploadFormat{Expected: "xlsx", Reason: "the dataset reads a workbook (.xlsx), and the file is not one"}
		}
		return "xlsx", nil
	case ingest.ParserJSONLines:
		if err := checkText(head); err != nil {
			return "", &httpapi.UploadFormat{Expected: "json_lines", Reason: err.Error()}
		}
		line, _, _ := bytes.Cut(bytes.TrimLeft(head, " \t\r\n"), []byte("\n"))
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || trimmed[0] != '{' || (len(head) < 4096 && !json.Valid(trimmed)) {
			return "", &httpapi.UploadFormat{Expected: "json_lines", Reason: "the dataset reads one JSON object on each line, and the first line is not one"}
		}
		return "json_lines", nil
	default:
		if err := checkText(head); err != nil {
			return "", &httpapi.UploadFormat{Expected: "csv", Reason: err.Error()}
		}
		if len(bytes.TrimSpace(head)) == 0 {
			return "", &httpapi.UploadFormat{Expected: "csv", Reason: "the file has no header line"}
		}
		return "csv", nil
	}
}

// checkText says that the start of a file is text: no NUL and UTF-8 (a character cut by the end of what was looked at is allowed).
func checkText(head []byte) error {
	if bytes.IndexByte(head, 0) >= 0 {
		return errors.New("the file is not text (it holds a NUL byte)")
	}
	cut := head
	for i := 0; i < utf8.UTFMax-1 && len(cut) > 0 && !utf8.Valid(cut); i++ {
		cut = cut[:len(cut)-1]
	}
	if !utf8.Valid(cut) {
		return errors.New("the file is not UTF-8 text")
	}
	return nil
}

type stagedFile struct {
	u    *uploadDesk
	tmp  string
	name string
	res  httpapi.UploadFile
	done bool
}

func (s *stagedFile) Result() httpapi.UploadFile { return s.res }

func (s *stagedFile) Commit() (bool, error) {
	_, err := s.u.inbox.root.Lstat(s.name)
	replaced := err == nil
	if err := s.u.inbox.root.Rename(s.tmp, s.name); err != nil {
		return false, kernel.Wrap(kernel.CodeInternal, err, "cannot put the file in the input folder")
	}
	s.done = true
	return replaced, nil
}

func (s *stagedFile) Abort() {
	if !s.done {
		_ = s.u.inbox.root.Remove(s.tmp)
	}
}

// Files implements httpapi.SourceUploads.
func (u *uploadDesk) Files(ctx context.Context, source string) ([]httpapi.UploadFile, error) {
	src, _, err := u.ops.definition(ctx, httpapi.SourceOpInput{SourceID: source})
	if err != nil {
		return nil, err
	}
	if src.Adapter != ingest.AdapterFile || src.Connection == nil {
		return nil, kernel.Errorf(kernel.CodeConflict, "the source %s is not a file source, so it has no file to upload", source)
	}
	var out []httpapi.UploadFile
	for id, name := range src.Connection.Files {
		f := httpapi.UploadFile{Dataset: id, Name: name}
		if info, err := u.inbox.root.Lstat(name); err == nil && info.Mode().IsRegular() {
			f.Present, f.Size, f.ModifiedAt = true, info.Size(), info.ModTime()
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dataset < out[j].Dataset })
	return out, nil
}
