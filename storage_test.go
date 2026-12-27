package interlude

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const objectsURL = "/projects/proj_1/storage/objects"

// fakeStorage serves both the API and the presigned PUT target.
func fakeStorage(t *testing.T, putStatus int) *fakeAPI {
	var api *fakeAPI
	api = newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch {
		case r.Method == "PUT":
			w.WriteHeader(putStatus)
		case r.Method == "POST" && r.URL.Path == objectsURL:
			answer(w, 201, map[string]any{"object_id": "obj_1", "put_url": api.URL + "/upload/obj_1?X-Amz-Signature=abc"}, nil)
		case r.URL.Path == objectsURL+"/obj_1/confirm":
			answer(w, 200, map[string]any{
				"id": "obj_1", "project_id": "proj_1", "provider": "interlude", "file_name": "notes.txt",
				"content_type": "text/plain", "size_bytes": 5, "created_at": "2026-11-14T10:00:00.123456789Z",
			}, nil)
		case r.Method == "GET" && r.URL.Path == objectsURL:
			answer(w, 200, map[string]any{"objects": []any{map[string]any{"id": "obj_1"}}}, nil)
		case r.Method == "GET":
			answer(w, 200, map[string]any{"object": map[string]any{"id": "obj_1"}, "download_url": "https://dl"}, nil)
		case r.Method == "DELETE":
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
	return api
}

func TestUploadRunsTheThreeSteps(t *testing.T) {
	api := fakeStorage(t, 200)

	obj, err := serverClient(api).Storage.Upload(context.Background(), UploadInput{
		FileName: "notes.txt",
		Body:     strings.NewReader("hello"),
	})
	if err != nil {
		t.Fatal(err)
	}

	reqs := api.all()
	if len(reqs) != 3 {
		t.Fatalf("%d requests, want 3", len(reqs))
	}
	presign, put, confirm := reqs[0], reqs[1], reqs[2]
	b := jsonBody(t, presign.Body)
	if b["file_name"] != "notes.txt" || !strings.HasPrefix(b["content_type"].(string), "text/plain") || b["size_bytes"] != float64(5) {
		t.Errorf("presign body = %v", b)
	}
	if presign.Header.Get("X-API-Key") != testAPIKey {
		t.Error("presign is missing the API key")
	}
	if put.Method != "PUT" || string(put.Body) != "hello" {
		t.Errorf("put = %s %q", put.Method, put.Body)
	}
	// The presigned URL is the authorisation; no Interlude credential leaks
	// to object storage.
	if put.Header.Get("X-API-Key") != "" || put.Header.Get("Authorization") != "" {
		t.Errorf("put headers = %v", put.Header)
	}
	if confirm.Path != objectsURL+"/obj_1/confirm" {
		t.Errorf("confirm path = %q", confirm.Path)
	}
	if obj.ID != "obj_1" || obj.SizeBytes != 5 {
		t.Errorf("obj = %+v", obj)
	}
}

func TestUploadFileUsesItsNameAndSizeAndDoesNotCloseCallersFile(t *testing.T) {
	api := fakeStorage(t, 200)
	path := filepath.Join(t.TempDir(), "report.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := serverClient(api).Storage.UploadFile(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	b := jsonBody(t, api.all()[0].Body)
	if b["file_name"] != "report.pdf" || b["content_type"] != "application/pdf" || b["size_bytes"] != float64(6) {
		t.Errorf("presign body = %v", b)
	}

	// A file the caller opened stays usable after Upload.
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := serverClient(api).Storage.Upload(context.Background(), UploadInput{FileName: "x.pdf", Body: f}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Errorf("caller's file was closed: %v", err)
	}
}

func TestUploadOfAnUnsizedReaderIsMeasured(t *testing.T) {
	api := fakeStorage(t, 200)

	_, err := serverClient(api).Storage.Upload(context.Background(), UploadInput{
		FileName: "x.bin",
		Body:     io.MultiReader(bytes.NewReader([]byte("he")), strings.NewReader("llo")),
	})
	if err != nil {
		t.Fatal(err)
	}
	if b := jsonBody(t, api.all()[0].Body); b["size_bytes"] != float64(5) || b["content_type"] != "application/octet-stream" {
		t.Errorf("presign body = %v", b)
	}
	if got := string(api.all()[1].Body); got != "hello" {
		t.Errorf("put body = %q", got)
	}
}

func TestUploadWithoutANameIsRefusedBeforeSending(t *testing.T) {
	api := fakeStorage(t, 200)

	_, err := serverClient(api).Storage.Upload(context.Background(), UploadInput{Body: strings.NewReader("x")})

	if e := asInterludeError(t, err); e.Code != "file_name_required" {
		t.Errorf("code = %q", e.Code)
	}
	if len(api.all()) != 0 {
		t.Error("a request was sent")
	}
}

func TestARefusedPutIsUploadFailedAndNothingIsConfirmed(t *testing.T) {
	api := fakeStorage(t, 403)

	_, err := serverClient(api).Storage.Upload(context.Background(), UploadInput{FileName: "a.txt", Body: strings.NewReader("x")})

	if e := asInterludeError(t, err); e.Code != "upload_failed" || e.StatusCode != 403 {
		t.Errorf("error = %+v", e)
	}
	if n := len(api.all()); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

func TestStorageListGetDelete(t *testing.T) {
	api := fakeStorage(t, 200)
	s := serverClient(api).Storage
	ctx := context.Background()

	if objs, err := s.List(ctx); err != nil || len(objs) != 1 {
		t.Errorf("List = %v, %v", objs, err)
	}
	if obj, err := s.Get(ctx, "obj_1"); err != nil || obj.DownloadURL != "https://dl" {
		t.Errorf("Get = %+v, %v", obj, err)
	}
	if err := s.Delete(ctx, "obj_1"); err != nil {
		t.Errorf("Delete: %v", err)
	}
}

func TestPublicUploadReturnsItsPermanentLink(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch {
		case r.Method == "PUT":
			w.WriteHeader(200)
		case r.URL.Path == objectsURL:
			answer(w, 201, map[string]any{"object_id": "obj_1", "put_url": "http://" + r.Host + "/upload/obj_1"}, nil)
		default:
			answer(w, 200, map[string]any{"id": "obj_1", "public": true, "end_user_id": nil}, nil)
		}
	})

	obj, err := serverClient(api).Storage.Upload(context.Background(), UploadInput{
		FileName: "gift.png", Body: strings.NewReader("hello"), Public: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if jsonBody(t, api.all()[0].Body)["public"] != true {
		t.Fatal("public was not sent")
	}
	if want := api.URL + "/projects/proj_1/storage/public/obj_1"; obj.URL != want || !obj.Public {
		t.Fatalf("URL = %q public=%v, want %q", obj.URL, obj.Public, want)
	}
}

func TestStorageSetAccessSendsTheRules(t *testing.T) {
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if r.Method != "PUT" || r.URL.Path != "/projects/proj_1/storage/access" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		answer(w, 200, map[string]any{"end_user_uploads": true, "max_file_bytes": 5242880, "max_user_bytes": 52428800, "content_types": []string{"image/png"}}, nil)
	})

	saved, err := serverClient(api).Storage.SetAccess(context.Background(), StorageAccess{EndUserUploads: true, ContentTypes: []string{"image/png"}})
	if err != nil {
		t.Fatal(err)
	}
	sent := jsonBody(t, api.all()[0].Body)
	if sent["end_user_uploads"] != true || sent["max_file_bytes"] != float64(0) || len(sent["content_types"].([]any)) != 1 {
		t.Fatalf("sent %v", sent)
	}
	if saved.MaxFileBytes != 5242880 || saved.ContentTypes[0] != "image/png" {
		t.Fatalf("saved %+v", saved)
	}
}
