package storage

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

/*
Local is a Store in a directory on local disk, for development and single-machine deploys. Each object is one file,
named by its key's SHA-256, so no key reaches outside the directory and keys like "a" and "a/b" both fit. The file
starts with a JSON line of the object's key, content type and ETag, then its bytes. Put writes a temporary file and
renames it over the object, so a Get sees the old object or the new one, never part of one. A process that dies
mid-Put leaves its temporary file, named ".put-*", in the directory: nothing removes those, so clean them up by hand
(any not being written, e.g. older than a day) if crashes pile them up.
*/
type Local struct {
	dir string
}

var _ Store = (*Local)(nil)

// localHeader is the first line of an object's file
type localHeader struct {
	Key         string `json:"key"`
	ContentType string `json:"content_type"`
	ETag        string `json:"etag"`
}

// NewLocal returns a Store in dir, creating it when missing.
func NewLocal(dir string) (*Local, error) {
	if dir == "" {
		return nil, errors.New("storage: local directory is empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("storage: local directory %s: %w", dir, err)
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("storage: create local directory: %w", err)
	}
	return &Local{dir: abs}, nil
}

// path is key's file: its SHA-256 in hex, under a directory of the hash's first two characters
func (l *Local) path(key string) (string, error) {
	if key == "" {
		return "", errors.New("storage: empty key")
	}
	sum := sha256.Sum256([]byte(key))
	name := hex.EncodeToString(sum[:])
	return filepath.Join(l.dir, name[:2], name), nil
}

func (l *Local) Put(ctx context.Context, input PutInput) (err error) {
	path, err := l.path(input.Key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("put object %s: %w", input.Key, err)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".put-*")
	if err != nil {
		return fmt.Errorf("put object %s: %w", input.Key, err)
	}
	defer func() {
		file.Close()
		if err != nil {
			os.Remove(file.Name())
		}
	}()
	// the ETag is random, new on each Put, not the body's MD5 (S3's multipart ones aren't either): the header line comes
	// first, before the body is read
	header, err := json.Marshal(localHeader{Key: input.Key, ContentType: input.ContentType, ETag: `"` + rand.Text() + `"`})
	if err != nil {
		return fmt.Errorf("put object %s: %w", input.Key, err)
	}
	out := bufio.NewWriter(file)
	if _, err = out.Write(append(header, '\n')); err == nil {
		if _, err = io.Copy(out, ctxReader{ctx, input.Body}); err == nil {
			err = out.Flush()
		}
	}
	if err == nil {
		err = file.Sync()
	}
	if err == nil {
		err = file.Close()
	}
	if err == nil {
		err = os.Rename(file.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("put object %s: %w", input.Key, err)
	}
	return nil
}

func (l *Local) Get(ctx context.Context, key string) (Object, error) {
	path, err := l.path(key)
	if err != nil {
		return Object{}, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return Object{}, ErrNotFound
	}
	if err != nil {
		return Object{}, fmt.Errorf("get object %s: %w", key, err)
	}
	object, err := readLocal(file)
	if err != nil {
		file.Close()
		return Object{}, fmt.Errorf("get object %s: %w", key, err)
	}
	return object, nil
}

// readLocal is the object in file, its Body reading the rest of file and closing it
func readLocal(file *os.File) (Object, error) {
	info, err := file.Stat()
	if err != nil {
		return Object{}, err
	}
	reader := bufio.NewReader(file)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return Object{}, fmt.Errorf("reading header: %w", err)
	}
	var header localHeader
	if err := json.Unmarshal(line, &header); err != nil {
		return Object{}, fmt.Errorf("reading header: %w", err)
	}
	return Object{
		Body: struct {
			io.Reader
			io.Closer
		}{reader, file},
		SizeBytes:    info.Size() - int64(len(line)),
		ContentType:  header.ContentType,
		ETag:         header.ETag,
		LastModified: info.ModTime().UTC(),
	}, nil
}

func (l *Local) Delete(ctx context.Context, key string) error {
	path, err := l.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete object %s: %w", key, err)
	}
	return nil
}

// ctxReader stops reading once ctx is done, so a canceled request stops its upload
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
