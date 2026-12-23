package filestore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveOpenDelete(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "files"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	if err := store.Save(ctx, "image-1", []byte("hello")); err != nil {
		t.Fatalf("Save: %v", err)
	}
	file, err := store.Open(ctx, "image-1")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	buf := make([]byte, 5)
	if _, err := file.Read(buf); err != nil {
		t.Fatalf("Read: %v", err)
	}
	_ = file.Close()
	if string(buf) != "hello" {
		t.Fatalf("content = %q", buf)
	}
	info, err := os.Stat(filepath.Join(store.dir, "image-1"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions = %o", info.Mode().Perm())
	}
	if err := store.Delete(ctx, "image-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := store.Delete(ctx, "image-1"); err != nil {
		t.Fatalf("Delete missing should be idempotent: %v", err)
	}
	if _, err := store.Open(ctx, "image-1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected not exist, got %v", err)
	}
}

func TestRejectsUnsafeKeysAndEmptyDir(t *testing.T) {
	if _, err := New(""); err == nil {
		t.Fatal("expected empty directory error")
	}
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", "../escape", "a/b", "a b", "é"} {
		if err := store.Save(context.Background(), key, []byte("x")); err == nil {
			t.Errorf("expected invalid key error for %q", key)
		}
	}
}
