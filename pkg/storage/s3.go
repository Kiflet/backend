package storage

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/kiflet/backend/pkg/tracing"
)

// presignedLasts is how long a presigned URL works, unless it is asked for otherwise.
const presignedLasts = 15 * time.Minute

// S3 keeps files in a bucket.
type S3 struct {
	client *s3.Client
	// presign signs URLs for browsers and phones, for the public endpoint
	// when there is one.
	presign *s3.PresignClient
	bucket  string
}

// S3Config is an S3 bucket's settings.
type S3Config struct {
	Bucket, Region    string
	Endpoint          string // empty: AWS
	AccessKey, Secret string
	UseSSL            bool
	// ForcePathStyle addresses the bucket in the path
	// (https://files.example/kiflet/key) rather than the host name
	// (https://kiflet.files.example/key), which needs a wildcard name and
	// certificate. Garage behind Caddy wants it. Plain http:// endpoints
	// always use it.
	ForcePathStyle bool
	// PublicEndpoint is the address browsers and phones reach the store
	// at, which presigned URLs are signed for, when the app reaches it at
	// another (http://garage:3900 inside the compose network). Empty: the
	// same as Endpoint.
	PublicEndpoint string
}

// NewS3 connects to a bucket; nothing is sent until the first call.
func NewS3(c S3Config) (*S3, error) {
	if c.Bucket == "" {
		return nil, errors.New("bucket name is required")
	}
	var opts []func(*config.LoadOptions) error
	if c.AccessKey != "" && c.Secret != "" {
		opts = append(opts, config.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(c.AccessKey, c.Secret, ""),
		))
	}
	//nolint:forbidigo // reads the environment and files: there is nothing to give up waiting for
	cfg, err := config.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		return nil, fmt.Errorf("the AWS settings: %w", err)
	}
	client := c.client(cfg, c.Endpoint)
	public := client
	if c.PublicEndpoint != "" {
		public = c.client(cfg, c.PublicEndpoint)
	}
	return &S3{client: client, presign: s3.NewPresignClient(public), bucket: c.Bucket}, nil
}

// client calls the store at an endpoint.
func (c S3Config) client(cfg aws.Config, endpoint string) *s3.Client {
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.Region = cmp.Or(c.Region, "us-east-1")
		o.HTTPClient = traced{o.HTTPClient}
		if endpoint == "" {
			return
		}
		o.BaseEndpoint = aws.String(endpoint)
		if c.ForcePathStyle || (!c.UseSSL && strings.HasPrefix(endpoint, "http://")) {
			o.UsePathStyle = true
		}
		// S3-compatible stores differ in their support for the SDK's
		// default integrity checksums, and the SDK logs a warning for
		// every download that lacks one. Send and check them only
		// where S3 requires them.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
}

// traced makes a span of each call to the store.
type traced struct{ next s3.HTTPClient }

func (t traced) Do(r *http.Request) (*http.Response, error) {
	return tracing.Transport("files", via(t.next.Do)).RoundTrip(r)
}

// via is a function as an http.RoundTripper.
type via func(*http.Request) (*http.Response, error)

func (v via) RoundTrip(r *http.Request) (*http.Response, error) { return v(r) }

// key is a path as S3 names it. Without one, a call would be about the bucket itself.
func key(path string) (*string, error) {
	if path == "" {
		return nil, ErrInvalidPath
	}
	return aws.String(strings.TrimPrefix(path, "/")), nil
}

// Upload is Storage's.
func (s *S3) Upload(ctx context.Context, path string, r io.Reader, contentType string) (string, error) {
	k, err := key(path)
	if err != nil {
		return "", err
	}
	if _, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &s.bucket, Key: k, Body: r, ContentType: &contentType,
	}); err != nil {
		return "", fmt.Errorf("upload to S3: %w", err)
	}
	return *k, nil
}

// Download is Storage's.
func (s *S3) Download(ctx context.Context, path string) (io.ReadCloser, error) {
	k, err := key(path)
	if err != nil {
		return nil, err
	}
	got, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: k})
	if _, gone := errors.AsType[*types.NoSuchKey](err); gone {
		return nil, ErrFileNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("download from S3: %w", err)
	}
	return got.Body, nil
}

// Delete is Storage's.
func (s *S3) Delete(ctx context.Context, path string) error {
	k, err := key(path)
	if err != nil {
		return err
	}
	if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: k}); err != nil {
		return fmt.Errorf("delete from S3: %w", err)
	}
	return nil
}

// Object is a file in the bucket, as a listing has it.
type Object struct {
	Key  string
	Size int64
	// ETag changes with the content: its MD5, unless it was uploaded in
	// parts.
	ETag string
}

// List is every file in the bucket, in the order of their keys. An error is
// the last of it.
func (s *S3) List(ctx context.Context) iter.Seq2[Object, error] {
	return func(yield func(Object, error) bool) {
		pages := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{Bucket: &s.bucket})
		for pages.HasMorePages() {
			page, err := pages.NextPage(ctx)
			if err != nil {
				yield(Object{}, fmt.Errorf("list S3: %w", err))
				return
			}
			for _, o := range page.Contents {
				if !yield(Object{
					Key: aws.ToString(o.Key), Size: aws.ToInt64(o.Size), ETag: strings.Trim(aws.ToString(o.ETag), `"`),
				}, nil) {
					return
				}
			}
		}
	}
}

// GetURL is a presigned URL that a phone or browser reads one file by, for 15 minutes.
func (s *S3) GetURL(ctx context.Context, path string) (string, error) {
	k, err := key(path)
	if err != nil {
		return "", err
	}
	req, err := s.presign.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: k},
		s3.WithPresignExpires(presignedLasts))
	if err != nil {
		return "", fmt.Errorf("presign a download: %w", err)
	}
	return req.URL, nil
}

// PutURL is a presigned URL a phone or browser uploads one file to, for
// p.Expires. The upload must send p's Content-Type, and its Content-MD5
// when p has one: both are signed, and storage refuses a body whose MD5
// isn't that one.
func (s *S3) PutURL(ctx context.Context, path string, p Put) (string, error) {
	k, err := key(path)
	if err != nil {
		return "", err
	}
	in := &s3.PutObjectInput{Bucket: &s.bucket, Key: k, ContentType: &p.ContentType}
	if len(p.MD5) > 0 {
		in.ContentMD5 = aws.String(base64.StdEncoding.EncodeToString(p.MD5))
	}
	req, err := s.presign.PresignPutObject(ctx, in, s3.WithPresignExpires(cmp.Or(p.Expires, presignedLasts)))
	if err != nil {
		return "", fmt.Errorf("presign an upload: %w", err)
	}
	return req.URL, nil
}
