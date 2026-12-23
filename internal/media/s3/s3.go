// Package s3 implements media.Blobs on S3-compatible storage (RustFS locally, Backblaze B2 in production).
package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"zencial/internal/media"
)

var _ media.Blobs = (*S3)(nil)

type S3 struct {
	client *s3.Client
	bucket string
}

func NewS3(endpoint, region, key, secret, bucket string) *S3 {
	c := s3.New(s3.Options{
		BaseEndpoint: aws.String(endpoint),
		Region:       region,
		Credentials:  credentials.NewStaticCredentialsProvider(key, secret, ""),
		UsePathStyle: true,
		// RustFS/SeaweedFS don't need the newer default checksums.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return &S3{client: c, bucket: bucket}
}

// EnsureBucket creates the bucket on first start (local dev).
func (s *S3) EnsureBucket(ctx context.Context) error {
	_, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &s.bucket})
	if err == nil {
		return nil
	}
	_, err = s.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &s.bucket})
	var owned *types.BucketAlreadyOwnedByYou
	if errors.As(err, &owned) {
		return nil
	}
	return err
}

func (s *S3) Put(ctx context.Context, key, contentType string, body io.ReadSeeker, size int64) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &s.bucket, Key: &key, Body: body, ContentType: &contentType, ContentLength: &size,
	})
	return err
}

func (s *S3) Get(ctx context.Context, key, rng string) (*media.Object, error) {
	in := &s3.GetObjectInput{Bucket: &s.bucket, Key: &key}
	if rng != "" {
		in.Range = &rng
	}
	out, err := s.client.GetObject(ctx, in)
	if err != nil && strings.Contains(err.Error(), "InvalidRange") {
		return nil, media.ErrBadRange
	}
	if err != nil {
		return nil, err
	}
	return &media.Object{
		Body: out.Body, ContentType: aws.ToString(out.ContentType),
		Length: aws.ToInt64(out.ContentLength), ContentRange: aws.ToString(out.ContentRange),
	}, nil
}

// Delete tries every key, a few at a time, and reports the ones that failed.
func (s *S3) Delete(ctx context.Context, keys ...string) error {
	errs := make([]error, len(keys))
	slots := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, k := range keys {
		if k == "" {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: &k}); err != nil {
				errs[i] = fmt.Errorf("%s: %w", k, err)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}
