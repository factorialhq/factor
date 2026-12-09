package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

type fakeS3Client struct {
	putInput    *s3.PutObjectInput
	getOutput   *s3.GetObjectOutput
	getError    error
	deleteInput *s3.DeleteObjectInput

	// multipart: the uploader sends parts concurrently
	mu            sync.Mutex
	parts         map[int32][]byte
	uploadPartErr error
	created       int
	completed     *s3.CompleteMultipartUploadInput
	aborted       bool
}

func (f *fakeS3Client) PutObject(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	f.putInput = input
	return &s3.PutObjectOutput{}, nil
}

func (f *fakeS3Client) CreateMultipartUpload(context.Context, *s3.CreateMultipartUploadInput, ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created++
	f.parts = map[int32][]byte{}
	return &s3.CreateMultipartUploadOutput{UploadId: aws.String("upload-1")}, nil
}

func (f *fakeS3Client) UploadPart(_ context.Context, input *s3.UploadPartInput, _ ...func(*s3.Options)) (*s3.UploadPartOutput, error) {
	body, err := io.ReadAll(input.Body)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.uploadPartErr != nil {
		return nil, f.uploadPartErr
	}
	f.parts[aws.ToInt32(input.PartNumber)] = body
	return &s3.UploadPartOutput{ETag: aws.String("etag")}, nil
}

func (f *fakeS3Client) CompleteMultipartUpload(_ context.Context, input *s3.CompleteMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.completed = input
	return &s3.CompleteMultipartUploadOutput{}, nil
}

func (f *fakeS3Client) AbortMultipartUpload(context.Context, *s3.AbortMultipartUploadInput, ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborted = true
	return &s3.AbortMultipartUploadOutput{}, nil
}

// the parts the completed upload names, joined in part order
func (f *fakeS3Client) assembled(t *testing.T) []byte {
	t.Helper()
	if f.completed == nil {
		t.Fatal("multipart upload not completed")
	}
	completed := f.completed.MultipartUpload.Parts
	sort.Slice(completed, func(i, j int) bool {
		return aws.ToInt32(completed[i].PartNumber) < aws.ToInt32(completed[j].PartNumber)
	})
	var out bytes.Buffer
	for _, part := range completed {
		out.Write(f.parts[aws.ToInt32(part.PartNumber)])
	}
	return out.Bytes()
}

func (f *fakeS3Client) GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	return f.getOutput, f.getError
}

func (f *fakeS3Client) DeleteObject(_ context.Context, input *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	f.deleteInput = input
	return &s3.DeleteObjectOutput{}, nil
}

func TestS3PutAndDeleteUseConfiguredBucket(t *testing.T) {
	client := &fakeS3Client{}
	store := &S3{bucket: "tenant-local", client: client}
	err := store.Put(context.Background(), PutInput{
		Key:         "files/one",
		Body:        strings.NewReader("image"),
		SizeBytes:   5,
		ContentType: "image/png",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := aws.ToString(client.putInput.Bucket); got != "tenant-local" {
		t.Fatalf("bucket = %q", got)
	}
	if got := aws.ToString(client.putInput.Key); got != "files/one" {
		t.Fatalf("key = %q", got)
	}
	if err := store.Delete(context.Background(), "files/one"); err != nil {
		t.Fatal(err)
	}
	if got := aws.ToString(client.deleteInput.Key); got != "files/one" {
		t.Fatalf("deleted key = %q", got)
	}
}

func TestS3GetMapsMissingObjects(t *testing.T) {
	client := &fakeS3Client{getError: &smithy.GenericAPIError{Code: "NoSuchKey", Message: "missing"}}
	store := &S3{bucket: "tenant-local", client: client}
	_, err := store.Get(context.Background(), "files/missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	client.getError = nil
	client.getOutput = &s3.GetObjectOutput{
		Body:          io.NopCloser(strings.NewReader("image")),
		ContentLength: aws.Int64(5),
		ContentType:   aws.String("image/png"),
	}
	object, err := store.Get(context.Background(), "files/one")
	if err != nil {
		t.Fatal(err)
	}
	defer object.Body.Close()
	if object.SizeBytes != 5 || object.ContentType != "image/png" {
		t.Fatalf("unexpected object metadata: %#v", object)
	}
}

// onlyReader hides a body's Seek, like a request body
type onlyReader struct{ io.Reader }

func patterned(size int) []byte {
	body := make([]byte, size)
	for i := range body {
		body[i] = byte(i * 7)
	}
	return body
}

func TestS3PutSmallSeekableIsOneRequest(t *testing.T) {
	client := &fakeS3Client{}
	store := &S3{bucket: "tenant-local", client: client}
	err := store.Put(context.Background(), PutInput{Key: "files/small", Body: bytes.NewReader(patterned(1024)), SizeBytes: 1024, ContentType: "model/gltf-binary"})
	if err != nil {
		t.Fatal(err)
	}
	if client.putInput == nil || client.created != 0 {
		t.Fatalf("expected one PutObject, got put=%v multipart=%d", client.putInput != nil, client.created)
	}
	if got := aws.ToInt64(client.putInput.ContentLength); got != 1024 {
		t.Fatalf("content length = %d", got)
	}
}

func TestS3PutLargeUnseekableGoesUpInParts(t *testing.T) {
	client := &fakeS3Client{}
	store := &S3{bucket: "tenant-local", client: client}
	body := patterned(20 << 20)
	err := store.Put(context.Background(), PutInput{Key: "files/large", Body: onlyReader{bytes.NewReader(body)}, SizeBytes: int64(len(body)), ContentType: "model/step"})
	if err != nil {
		t.Fatal(err)
	}
	if client.putInput != nil || client.created != 1 {
		t.Fatalf("expected one multipart upload, got put=%v multipart=%d", client.putInput != nil, client.created)
	}
	if len(client.parts) != 3 || len(client.parts[1]) != MULTIPART_PART_BYTES {
		t.Fatalf("expected 3 parts of %d bytes, got %d parts, first %d", MULTIPART_PART_BYTES, len(client.parts), len(client.parts[1]))
	}
	if got := aws.ToString(client.completed.Key); got != "files/large" {
		t.Fatalf("completed key = %q", got)
	}
	if !bytes.Equal(client.assembled(t), body) {
		t.Fatal("assembled parts differ from the body")
	}
}

func TestS3PutFailedPartAborts(t *testing.T) {
	client := &fakeS3Client{uploadPartErr: errors.New("connection reset")}
	store := &S3{bucket: "tenant-local", client: client}
	body := patterned(20 << 20)
	err := store.Put(context.Background(), PutInput{Key: "files/broken", Body: onlyReader{bytes.NewReader(body)}, SizeBytes: int64(len(body)), ContentType: "model/step"})
	if err == nil || !strings.Contains(err.Error(), "files/broken") {
		t.Fatalf("expected a put error naming the key, got %v", err)
	}
	if !client.aborted || client.completed != nil {
		t.Fatalf("expected the upload aborted, got aborted=%v completed=%v", client.aborted, client.completed != nil)
	}
}
