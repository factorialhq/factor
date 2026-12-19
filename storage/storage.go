/*
Package storage keeps objects (uploaded files, generated pages) under string keys behind one Store interface, backed by
S3 (any S3-compatible service, path-style, NewS3) or a directory on local disk (NewLocal), for development and
single-machine deploys. Tests can swap in their own Store, or a Local in a temporary directory.
*/
package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

// ErrNotFound is what Get returns for a key with no object.
var ErrNotFound = errors.New("object not found")

type PutInput struct {
	Key         string
	Body        io.Reader
	SizeBytes   int64
	ContentType string
}

// Object is a stored object; the caller closes Body.
type Object struct {
	Body         io.ReadCloser
	SizeBytes    int64
	ContentType  string
	ETag         string
	LastModified time.Time
}

type Store interface {
	Put(context.Context, PutInput) error
	// Get returns ErrNotFound when the key has no object.
	Get(context.Context, string) (Object, error)
	// Delete of a missing key is not an error.
	Delete(context.Context, string) error
}
