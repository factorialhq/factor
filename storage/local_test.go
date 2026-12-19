package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newLocal(t *testing.T) (*Local, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "files")
	store, err := NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	return store, dir
}

func getBody(t *testing.T, store Store, key string) (Object, []byte) {
	t.Helper()
	object, err := store.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer object.Body.Close()
	body, err := io.ReadAll(object.Body)
	if err != nil {
		t.Fatal(err)
	}
	return object, body
}

func TestLocalPutGetDelete(t *testing.T) {
	t.Parallel()
	store, _ := newLocal(t)
	ctx := context.Background()
	before := time.Now().Add(-time.Second)
	body := patterned(100_000)
	err := store.Put(ctx, PutInput{Key: "orgs/1/files/one", Body: onlyReader{bytes.NewReader(body)}, SizeBytes: int64(len(body)), ContentType: "image/png"})
	if err != nil {
		t.Fatal(err)
	}
	object, got := getBody(t, store, "orgs/1/files/one")
	if !bytes.Equal(got, body) {
		t.Fatal("body differs from what was put")
	}
	if object.SizeBytes != int64(len(body)) || object.ContentType != "image/png" || object.ETag == "" {
		t.Fatalf("unexpected object metadata: %#v", object)
	}
	if object.LastModified.Before(before) || object.LastModified.Location() != time.UTC {
		t.Fatalf("last modified = %v", object.LastModified)
	}

	// a put over an object replaces it, with a new ETag
	if err := store.Put(ctx, PutInput{Key: "orgs/1/files/one", Body: strings.NewReader("text"), SizeBytes: 4, ContentType: "text/plain"}); err != nil {
		t.Fatal(err)
	}
	replaced, got := getBody(t, store, "orgs/1/files/one")
	if string(got) != "text" || replaced.SizeBytes != 4 || replaced.ContentType != "text/plain" || replaced.ETag == object.ETag {
		t.Fatalf("unexpected replaced object %#v: %q", replaced, got)
	}

	if err := store.Delete(ctx, "orgs/1/files/one"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, "orgs/1/files/one"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	// deleting a missing key is not an error
	if err := store.Delete(ctx, "orgs/1/files/one"); err != nil {
		t.Fatal(err)
	}
}

func TestLocalMissingAndEmpty(t *testing.T) {
	t.Parallel()
	store, _ := newLocal(t)
	ctx := context.Background()
	if _, err := store.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := store.Put(ctx, PutInput{Key: "empty", Body: strings.NewReader("")}); err != nil {
		t.Fatal(err)
	}
	object, got := getBody(t, store, "empty")
	if len(got) != 0 || object.SizeBytes != 0 {
		t.Fatalf("expected an empty object, got %d bytes, size %d", len(got), object.SizeBytes)
	}
	if err := store.Put(ctx, PutInput{Key: "", Body: strings.NewReader("x")}); err == nil {
		t.Fatal("expected an error for an empty key")
	}
	if _, err := NewLocal(""); err == nil {
		t.Fatal("expected an error for an empty directory")
	}
}

// keys never name a path: ones that would climb out of the directory, or nest under another key, are objects inside it
func TestLocalKeysStayInTheDirectory(t *testing.T) {
	t.Parallel()
	store, dir := newLocal(t)
	ctx := context.Background()
	keys := []string{"../escape", "../../etc/passwd", "/abs/path", `..\windows`, "a", "a/b", "a/../a", "./a"}
	for _, key := range keys {
		if err := store.Put(ctx, PutInput{Key: key, Body: strings.NewReader(key)}); err != nil {
			t.Fatalf("put %q: %v", key, err)
		}
	}
	for _, key := range keys {
		if _, got := getBody(t, store, key); string(got) != key {
			t.Fatalf("get %q = %q", key, got)
		}
	}
	parent := filepath.Dir(dir)
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(dir) {
		t.Fatalf("expected only the store's directory beside it, got %v", entries)
	}
}

// a canceled put leaves no object, and no temporary file
func TestLocalCanceledPutLeavesNothing(t *testing.T) {
	t.Parallel()
	store, dir := newLocal(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := store.Put(ctx, PutInput{Key: "canceled", Body: strings.NewReader("body")})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if _, err := store.Get(context.Background(), "canceled"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			t.Errorf("left %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
