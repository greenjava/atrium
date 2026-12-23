package filestore

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestS3Store(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/")
		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			objects[path] = body
			w.Header().Set("ETag", `"test-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := objects[path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(objects, path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	store, err := NewS3(context.Background(), S3Options{
		Bucket: "test-bucket", Region: "us-east-1", Endpoint: server.URL,
		Prefix: "/atrium/", AccessKeyID: "key", SecretAccessKey: "secret", PathStyle: true,
	})
	if err != nil {
		t.Fatalf("NewS3: %v", err)
	}
	ctx := context.Background()
	if err := store.Save(ctx, "image-1", []byte("hello")); err != nil {
		t.Fatalf("Save: %v", err)
	}
	mu.Lock()
	stored := string(objects["test-bucket/atrium/image-1"])
	mu.Unlock()
	if stored != "hello" {
		t.Fatalf("unexpected stored object: %q", stored)
	}

	reader, err := store.Open(ctx, "image-1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	data, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello" {
		t.Fatalf("data = %q", data)
	}

	if _, err := store.Open(ctx, "missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected fs.ErrNotExist, got %v", err)
	}
	if err := store.Save(ctx, "../escape", []byte("x")); err == nil {
		t.Fatal("expected invalid key error")
	}
	if err := store.Delete(ctx, "image-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := store.Delete(ctx, "missing"); err != nil {
		t.Fatalf("Delete missing should be idempotent: %v", err)
	}
}

func TestS3OptionsValidation(t *testing.T) {
	ctx := context.Background()
	if _, err := NewS3(ctx, S3Options{}); err == nil {
		t.Fatal("expected empty bucket error")
	}
	if _, err := NewS3(ctx, S3Options{Bucket: "b", AccessKeyID: "key"}); err == nil {
		t.Fatal("expected credential pair error")
	}
}
