package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	// deprecated for feature/s3/transfermanager (aws-sdk-go-v2 discussion #3306), still maintained
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

const (
	// bodies past this, or any body that can't seek, go up in parts: the SDK signs each buffered part, where one PUT
	// would need the whole body seekable to sign it
	MULTIPART_THRESHOLD_BYTES = 16 << 20
	MULTIPART_PART_BYTES      = 8 << 20
	// parts in flight per upload; each holds a buffered part in memory
	MULTIPART_CONCURRENCY = 2
)

type s3API interface {
	manager.UploadAPIClient
	GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
}

type S3 struct {
	bucket string
	client s3API
}

var _ Store = (*S3)(nil)

// S3Config names a bucket on an S3-compatible service and the static credentials to reach it. All fields are required.
type S3Config struct {
	Bucket          string
	Endpoint        string
	Region          string
	AccessKeyID     string
	SecretAccessKey string
}

// NewS3 returns a Store on config's bucket, addressed path-style so S3-compatible services (R2, MinIO) work.
func NewS3(ctx context.Context, config S3Config) (*S3, error) {
	required := []struct {
		name  string
		value string
	}{
		{"Bucket", config.Bucket},
		{"Endpoint", config.Endpoint},
		{"Region", config.Region},
		{"AccessKeyID", config.AccessKeyID},
		{"SecretAccessKey", config.SecretAccessKey},
	}
	for _, input := range required {
		if strings.TrimSpace(input.value) == "" {
			return nil, fmt.Errorf("storage: S3Config.%s is empty", input.name)
		}
	}
	awsConfig, err := awsconfig.LoadDefaultConfig(
		ctx,
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			config.AccessKeyID,
			config.SecretAccessKey,
			"",
		)),
		awsconfig.WithRegion(config.Region),
	)
	if err != nil {
		return nil, fmt.Errorf("load S3 configuration: %w", err)
	}
	client := s3.NewFromConfig(awsConfig, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(strings.TrimRight(config.Endpoint, "/"))
		options.UsePathStyle = true
	})
	return &S3{bucket: config.Bucket, client: client}, nil
}

func (s *S3) Put(ctx context.Context, input PutInput) error {
	if _, seekable := input.Body.(io.ReadSeeker); seekable && input.SizeBytes <= MULTIPART_THRESHOLD_BYTES {
		_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
			Bucket:        aws.String(s.bucket),
			Key:           aws.String(input.Key),
			Body:          input.Body,
			ContentLength: aws.Int64(input.SizeBytes),
			ContentType:   aws.String(input.ContentType),
		})
		if err != nil {
			return fmt.Errorf("put object %s: %w", input.Key, err)
		}
		return nil
	}
	// memory stays at about a part per worker whatever the size; a failed upload aborts its parts
	uploader := manager.NewUploader(s.client, func(u *manager.Uploader) {
		u.PartSize = MULTIPART_PART_BYTES
		u.Concurrency = MULTIPART_CONCURRENCY
	})
	_, err := uploader.Upload(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(input.Key),
		Body:        input.Body,
		ContentType: aws.String(input.ContentType),
	})
	if err != nil {
		return fmt.Errorf("put object %s: %w", input.Key, err)
	}
	return nil
}

func (s *S3) Get(ctx context.Context, key string) (Object, error) {
	output, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		var apiError smithy.APIError
		if errors.As(err, &apiError) && (apiError.ErrorCode() == "NoSuchKey" || apiError.ErrorCode() == "NotFound") {
			return Object{}, ErrNotFound
		}
		return Object{}, fmt.Errorf("get object %s: %w", key, err)
	}
	object := Object{
		Body:        output.Body,
		SizeBytes:   aws.ToInt64(output.ContentLength),
		ContentType: aws.ToString(output.ContentType),
		ETag:        aws.ToString(output.ETag),
	}
	if output.LastModified != nil {
		object.LastModified = output.LastModified.UTC()
	}
	return object, nil
}

func (s *S3) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("delete object %s: %w", key, err)
	}
	return nil
}
