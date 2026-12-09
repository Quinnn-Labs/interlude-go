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
// StorageService.Get: a presigned link that expires. URL is set only for a
// public file: its permanent link, which anyone can open.
type StorageObject struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id"`
	Provider    string    `json:"provider"`
	FileName    string    `json:"file_name"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	CreatedAt   time.Time `json:"created_at"`
	// Public files open by URL for anyone, with no key or session.
	Public bool `json:"public"`
	// EndUserID is the end user who uploaded the file, or empty when a
	// server or the console did.
	EndUserID   string `json:"end_user_id"`
	URL         string `json:"-"`
	DownloadURL string `json:"-"`
}

// StorageAccess is what a project lets its end users upload. With
// EndUserUploads false they may not upload at all, which is the default.
type StorageAccess struct {
	EndUserUploads bool `json:"end_user_uploads"`
	// MaxFileBytes is the largest single file. Zero takes the default, 5 MB.
	MaxFileBytes int64 `json:"max_file_bytes"`
	// MaxUserBytes is the most one end user may store. Zero takes the
	// default, 50 MB.
	MaxUserBytes int64 `json:"max_user_bytes"`
	// ContentTypes lists the media types accepted, such as "image/png".
	// Empty accepts any.
	ContentTypes []string `json:"content_types"`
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
	// Public makes the file readable by anyone with its URL. Fixed at upload.
	Public bool
	// Size is Body's length in bytes. Optional when Body is an *os.File or
	// has a Len method (*bytes.Reader, *bytes.Buffer, *strings.Reader);
	// otherwise, when zero, Body is read into memory to measure it.
	Size int64
}

// StorageService uploads, lists, fetches and deletes a project's files.
//
// Needs the project's API key, or an account. A browser app's end users
// upload through the JavaScript SDK, when the project lets them (SetAccess).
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
// the bytes to it, then confirm. The bytes go straight to storage, never
// through the API, and the size is checked there before the file counts.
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
		"public":       in.Public,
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
	s.link(&obj)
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
	for i := range out.Objects {
		s.link(&out.Objects[i])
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
	s.link(&out.Object)
	return &out.Object, nil
}

// Delete removes a file.
func (s *StorageService) Delete(ctx context.Context, id string) error {
	return s.do(ctx, request{method: http.MethodDelete, path: "/" + segment(id)}, nil)
}

// PublicURL is the permanent link to a public file. Anyone can open it, with
// no key or session; a file that is not public answers 404. Makes no request.
func (s *StorageService) PublicURL(id string) (string, error) {
	projectID, err := s.c.requireProjectID("Storage")
	if err != nil {
		return "", err
	}
	return s.c.t.baseURL + "/projects/" + segment(projectID) + "/storage/public/" + segment(id), nil
}

// GetAccess returns what the project lets its end users upload. Needs an
// account session (Account.SignIn), not the API key.
func (s *StorageService) GetAccess(ctx context.Context) (*StorageAccess, error) {
	var out StorageAccess
	if err := s.doAt(ctx, "/access", request{method: http.MethodGet}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetAccess lets the project's end users upload from a browser app, within
// limits, or stops them. Needs the project owner's (or an admin's) account
// session, not the API key. Files already uploaded stay.
func (s *StorageService) SetAccess(ctx context.Context, access StorageAccess) (*StorageAccess, error) {
	if access.ContentTypes == nil {
		access.ContentTypes = []string{}
	}
	var out StorageAccess
	if err := s.doAt(ctx, "/access", request{method: http.MethodPut, body: access}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// link fills in a public file's URL.
func (s *StorageService) link(obj *StorageObject) {
	if obj.Public {
		obj.URL, _ = s.PublicURL(obj.ID)
	}
}

func (s *StorageService) do(ctx context.Context, r request, v any) error {
	return s.doAt(ctx, "/objects", r, v)
}

// doAt sends r to the project's storage route under sub (/objects, /access).
func (s *StorageService) doAt(ctx context.Context, sub string, r request, v any) error {
	projectID, err := s.c.requireProjectID("Storage")
	if err != nil {
		return err
	}
	r.path = "/projects/" + segment(projectID) + "/storage" + sub + r.path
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
