package interlude

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// StorageObject is a stored file's metadata. DownloadURL is set only by
// StorageService.Get: a presigned link that expires.
type StorageObject struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id"`
	Provider    string    `json:"provider"`
	FileName    string    `json:"file_name"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	CreatedAt   time.Time `json:"created_at"`
	DownloadURL string    `json:"-"`
}

// UploadInput is a file to upload.
type UploadInput struct {
	// FileName is required.
	FileName string
	// ContentType defaults to a guess from FileName's extension.
	ContentType string
	// Body is read from its current position to the end. The SDK never
	// closes it.
	Body io.Reader
	// Size is Body's length in bytes. Optional when Body is an *os.File or
	// has a Len method (*bytes.Reader, *bytes.Buffer, *strings.Reader);
	// otherwise, when zero, Body is read into memory to measure it.
	Size int64
}

// StorageService uploads, lists, fetches and deletes a project's files.
//
// Needs the project's API key, or an account. End users cannot reach storage
// directly; serve their files through your own server.
type StorageService struct {
	c *Client
}

// UploadFile uploads the file at path, named after it.
func (s *StorageService) UploadFile(ctx context.Context, path string) (*StorageObject, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return s.Upload(ctx, UploadInput{FileName: filepath.Base(path), Body: f})
}

// Upload uploads a file in one call, and returns its metadata.
//
// Behind this are three HTTP requests: ask the API for a presigned URL, PUT
// the bytes to it, then confirm. Cloudflare R2, where the bytes live, has no
// presigned POST, so the API cannot collapse them.
func (s *StorageService) Upload(ctx context.Context, in UploadInput) (*StorageObject, error) {
	if in.FileName == "" {
		return nil, sdkError("file_name_required", "UploadInput.FileName is required")
	}
	if in.Body == nil {
		in.Body = http.NoBody
	}
	if in.ContentType == "" {
		in.ContentType = mime.TypeByExtension(filepath.Ext(in.FileName))
		if in.ContentType == "" {
			in.ContentType = "application/octet-stream"
		}
	}
	body, size, err := sized(in.Body, in.Size)
	if err != nil {
		return nil, err
	}

	var presigned struct {
		ObjectID string `json:"object_id"`
		PutURL   string `json:"put_url"`
	}
	err = s.do(ctx, request{method: http.MethodPost, body: map[string]any{
		"file_name":    in.FileName,
		"content_type": in.ContentType,
		"size_bytes":   size,
	}}, &presigned)
	if err != nil {
		return nil, err
	}

	if err := s.put(ctx, presigned.PutURL, body, size, in.ContentType); err != nil {
		return nil, err
	}

	var obj StorageObject
	err = s.do(ctx, request{
		method: http.MethodPost,
		path:   "/" + segment(presigned.ObjectID) + "/confirm",
		body:   map[string]string{"file_name": in.FileName, "content_type": in.ContentType},
	}, &obj)
	if err != nil {
		return nil, err
	}
	return &obj, nil
}

// put sends the bytes straight to object storage. No Interlude credential
// goes on this request: the URL itself is the authorisation.
func (s *StorageService) put(ctx context.Context, putURL string, body io.Reader, size int64, contentType string) error {
	// LimitReader also hides Close, so the transport cannot close a file the
	// caller still owns.
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, io.LimitReader(body, size))
	if err != nil {
		return &Error{Code: "invalid_response", Message: "the API returned an unusable upload URL", cause: err}
	}
	req.ContentLength = size
	if size == 0 {
		req.Body = http.NoBody
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := s.c.t.http.Do(req)
	if err != nil {
		return &Error{Code: "network_error", Message: "could not reach storage to upload the file", cause: err}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 400 {
		return &Error{StatusCode: resp.StatusCode, Code: "upload_failed", Message: fmt.Sprintf("upload failed with status %d", resp.StatusCode)}
	}
	return nil
}

// List returns every file in the project.
func (s *StorageService) List(ctx context.Context) ([]StorageObject, error) {
	var out struct {
		Objects []StorageObject `json:"objects"`
	}
	if err := s.do(ctx, request{method: http.MethodGet}, &out); err != nil {
		return nil, err
	}
	return out.Objects, nil
}

// Get returns a file's metadata, with a presigned DownloadURL that expires.
func (s *StorageService) Get(ctx context.Context, id string) (*StorageObject, error) {
	var out struct {
		Object      StorageObject `json:"object"`
		DownloadURL string        `json:"download_url"`
	}
	if err := s.do(ctx, request{method: http.MethodGet, path: "/" + segment(id)}, &out); err != nil {
		return nil, err
	}
	out.Object.DownloadURL = out.DownloadURL
	return &out.Object, nil
}

// Delete removes a file.
func (s *StorageService) Delete(ctx context.Context, id string) error {
	return s.do(ctx, request{method: http.MethodDelete, path: "/" + segment(id)}, nil)
}

func (s *StorageService) do(ctx context.Context, r request, v any) error {
	projectID, err := s.c.requireProjectID("Storage")
	if err != nil {
		return err
	}
	r.path = "/projects/" + segment(projectID) + "/storage/objects" + r.path
	return s.c.t.do(ctx, s.c.serverCredentials(), r, v)
}

// sized returns the body and how many bytes it holds. The API needs the size
// before the upload starts, and object storage needs a Content-Length.
func sized(body io.Reader, size int64) (io.Reader, int64, error) {
	if size > 0 {
		return body, size, nil
	}
	switch b := body.(type) {
	case interface{ Len() int }:
		return body, int64(b.Len()), nil
	case *os.File:
		info, err := b.Stat()
		if err == nil && info.Mode().IsRegular() {
			pos, err := b.Seek(0, io.SeekCurrent)
			if err == nil {
				return body, info.Size() - pos, nil
			}
		}
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, 0, &Error{Code: "read_failed", Message: "could not read the file to upload: " + err.Error(), cause: err}
	}
	return bytes.NewReader(data), int64(len(data)), nil
}
