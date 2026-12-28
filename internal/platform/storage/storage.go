// Package storage integrates S3-compatible private object storage (Neon Object
// Storage) using path-style SigV4 addressing, strict key/MIME validation, and
// short-lived presigned URLs.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/google/uuid"
)

const (
	// DefaultBucket is the private Neon Object Storage bucket for payment assets.
	DefaultBucket = "payment-assets"
	// DefaultMaxBytes caps single-request uploads at 5 MiB by default.
	DefaultMaxBytes int64 = 5 << 20
	// DefaultPresignTTL bounds presigned GET/PUT links to short-lived access.
	DefaultPresignTTL = 5 * time.Minute
	// MaxPresignTTL prevents issuing excessively long-lived presigned URLs.
	MaxPresignTTL = 15 * time.Minute
)

// Supported object-key prefix categories under the payment-assets bucket.
const (
	CategoryDisputes          = "disputes"
	CategoryInvoices          = "invoices"
	CategoryReceipts          = "receipts"
	CategoryMerchantDocuments = "merchant-documents"
	CategoryAttachments       = "attachments"
)

var allowedCategories = []string{
	CategoryDisputes,
	CategoryInvoices,
	CategoryReceipts,
	CategoryMerchantDocuments,
	CategoryAttachments,
}

// allowedTypes maps allowed MIME types to their permitted lowercase file extensions.
var allowedTypes = map[string][]string{
	"application/pdf":  {".pdf"},
	"image/png":        {".png"},
	"image/jpeg":       {".jpg", ".jpeg"},
	"image/webp":       {".webp"},
	"text/plain":       {".txt"},
	"text/csv":         {".csv"},
	"application/json": {".json"},
}

var (
	// ErrObjectNotFound indicates the object does not exist in storage.
	ErrObjectNotFound = fmt.Errorf("object %w", apperr.ErrNotFound)
	// ErrStorageForbidden indicates storage credentials lack permission or access was denied.
	ErrStorageForbidden = fmt.Errorf("storage %w", apperr.ErrForbidden)
)

var resourceIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

// Config holds the settings required to connect to Neon Object Storage.
type Config struct {
	Endpoint        string
	Region          string
	AccessKeyID     string
	SecretAccessKey string
	Bucket          string
	MaxBytes        int64
	PresignTTL      time.Duration
}

// Configured reports whether all required S3 connection fields are set.
func (c Config) Configured() bool {
	return c.Endpoint != "" && c.Region != "" && c.AccessKeyID != "" && c.SecretAccessKey != ""
}

// Validate checks that partial or invalid storage settings are caught at startup.
func (c Config) Validate() error {
	anySet := c.Endpoint != "" || c.Region != "" || c.AccessKeyID != "" || c.SecretAccessKey != ""
	if !anySet {
		return nil
	}
	if c.Endpoint == "" {
		return errors.New("AWS_ENDPOINT_URL_S3 is required when object storage is configured")
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("AWS_ENDPOINT_URL_S3 must be a valid http/https URL")
	}
	if c.Region == "" {
		return errors.New("AWS_REGION is required when object storage is configured")
	}
	if c.AccessKeyID == "" {
		return errors.New("AWS_ACCESS_KEY_ID is required when object storage is configured")
	}
	if c.SecretAccessKey == "" {
		return errors.New("AWS_SECRET_ACCESS_KEY is required when object storage is configured")
	}
	if c.MaxBytes < 0 {
		return errors.New("STORAGE_MAX_BYTES must be positive")
	}
	if c.PresignTTL < 0 || c.PresignTTL > MaxPresignTTL {
		return fmt.Errorf("STORAGE_URL_TTL must be between 1s and %s", MaxPresignTTL)
	}
	return nil
}

// Object is a downloaded object stream and its metadata.
type Object struct {
	Body          io.ReadCloser
	ContentType   string
	ContentLength int64
	ETag          string
}

// ObjectInfo describes an object returned by Head.
type ObjectInfo struct {
	ContentType   string
	ContentLength int64
	ETag          string
}

// PresignedURL is a short-lived signed URL for direct upload or download.
type PresignedURL struct {
	URL       string
	Method    string
	ExpiresAt time.Time
}

// Store abstracts private object storage operations so tests can swap an in-memory double.
type Store interface {
	Bucket() string
	MaxSizeBytes() int64
	PresignTTL() time.Duration
	Put(ctx context.Context, key, contentType string, body io.Reader, size int64, metadata map[string]string) error
	Get(ctx context.Context, key string) (*Object, error)
	Head(ctx context.Context, key string) (ObjectInfo, error)
	Delete(ctx context.Context, key string) error
	PresignGet(ctx context.Context, key, downloadFilename string, ttl time.Duration) (PresignedURL, error)
	PresignPut(ctx context.Context, key, contentType string, size int64, ttl time.Duration) (PresignedURL, error)
}

// S3Client implements Store against Neon Object Storage using AWS SDK v2 S3.
type S3Client struct {
	client     *s3.Client
	presign    *s3.PresignClient
	bucket     string
	maxBytes   int64
	presignTTL time.Duration
}

// NewS3Client builds a path-style SigV4 S3 client configured for Neon Object Storage.
func NewS3Client(cfg Config) (*S3Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if !cfg.Configured() {
		return nil, errors.New("storage: incomplete configuration")
	}
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		bucket = DefaultBucket
	}
	maxBytes := cfg.MaxBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxBytes
	}
	ttl := cfg.PresignTTL
	if ttl == 0 {
		ttl = DefaultPresignTTL
	}
	if ttl > MaxPresignTTL {
		ttl = MaxPresignTTL
	}

	awsCfg := aws.Config{
		Region:      cfg.Region,
		Credentials: credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		// Neon Object Storage requires path-style addressing and SigV4.
		o.UsePathStyle = true
		o.BaseEndpoint = aws.String(cfg.Endpoint)
		// Avoid aws-chunked trailing checksum headers on third-party S3 backends.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return &S3Client{
		client:     client,
		presign:    s3.NewPresignClient(client),
		bucket:     bucket,
		maxBytes:   maxBytes,
		presignTTL: ttl,
	}, nil
}

func (c *S3Client) Bucket() string            { return c.bucket }
func (c *S3Client) MaxSizeBytes() int64       { return c.maxBytes }
func (c *S3Client) PresignTTL() time.Duration { return c.presignTTL }

// Put uploads an object to the configured private bucket.
func (c *S3Client) Put(
	ctx context.Context, key, contentType string, body io.Reader, size int64, metadata map[string]string,
) error {
	if err := ValidateObjectKey(key); err != nil {
		return err
	}
	input := &s3.PutObjectInput{
		Bucket:             aws.String(c.bucket),
		Key:                aws.String(key),
		Body:               body,
		ContentType:        aws.String(contentType),
		ContentLength:      aws.Int64(size),
		ContentDisposition: aws.String("attachment"),
		Metadata:           metadata,
	}
	if _, err := c.client.PutObject(ctx, input); err != nil {
		return mapS3Error("put", err)
	}
	return nil
}

// Get downloads an object from the private bucket.
func (c *S3Client) Get(ctx context.Context, key string) (*Object, error) {
	if err := ValidateObjectKey(key); err != nil {
		return nil, err
	}
	out, err := c.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, mapS3Error("get", err)
	}
	return &Object{
		Body:          out.Body,
		ContentType:   aws.ToString(out.ContentType),
		ContentLength: aws.ToInt64(out.ContentLength),
		ETag:          aws.ToString(out.ETag),
	}, nil
}

// Head reads object metadata without downloading bytes.
func (c *S3Client) Head(ctx context.Context, key string) (ObjectInfo, error) {
	if err := ValidateObjectKey(key); err != nil {
		return ObjectInfo{}, err
	}
	out, err := c.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return ObjectInfo{}, mapS3Error("head", err)
	}
	return ObjectInfo{
		ContentType:   aws.ToString(out.ContentType),
		ContentLength: aws.ToInt64(out.ContentLength),
		ETag:          aws.ToString(out.ETag),
	}, nil
}

// Delete removes an object from the private bucket. Missing objects are not errors.
func (c *S3Client) Delete(ctx context.Context, key string) error {
	if err := ValidateObjectKey(key); err != nil {
		return err
	}
	_, err := c.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		mapped := mapS3Error("delete", err)
		if errors.Is(mapped, ErrObjectNotFound) {
			return nil
		}
		return mapped
	}
	return nil
}

// PresignGet issues a short-lived SigV4 GET URL for a single object key.
func (c *S3Client) PresignGet(
	ctx context.Context, key, downloadFilename string, ttl time.Duration,
) (PresignedURL, error) {
	if err := ValidateObjectKey(key); err != nil {
		return PresignedURL{}, err
	}
	ttl = c.clampTTL(ttl)
	disp := "attachment"
	if safe, _, err := SanitizeFilename(downloadFilename); err == nil {
		disp = fmt.Sprintf(`attachment; filename="%s"`, safe)
	}
	req, err := c.presign.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket:                     aws.String(c.bucket),
		Key:                        aws.String(key),
		ResponseContentDisposition: aws.String(disp),
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return PresignedURL{}, fmt.Errorf("storage: presign get: %w", err)
	}
	return PresignedURL{
		URL:       req.URL,
		Method:    req.Method,
		ExpiresAt: time.Now().UTC().Add(ttl),
	}, nil
}

// PresignPut issues a short-lived SigV4 PUT URL for uploading one exact object key.
func (c *S3Client) PresignPut(
	ctx context.Context, key, contentType string, size int64, ttl time.Duration,
) (PresignedURL, error) {
	if err := ValidateObjectKey(key); err != nil {
		return PresignedURL{}, err
	}
	if size <= 0 || size > c.maxBytes {
		return PresignedURL{}, fmt.Errorf("storage: invalid upload size %d", size)
	}
	ttl = c.clampTTL(ttl)
	req, err := c.presign.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(c.bucket),
		Key:           aws.String(key),
		ContentType:   aws.String(contentType),
		ContentLength: aws.Int64(size),
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return PresignedURL{}, fmt.Errorf("storage: presign put: %w", err)
	}
	return PresignedURL{
		URL:       req.URL,
		Method:    req.Method,
		ExpiresAt: time.Now().UTC().Add(ttl),
	}, nil
}

func (c *S3Client) clampTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return c.presignTTL
	}
	return min(ttl, MaxPresignTTL)
}

func mapS3Error(op string, err error) error {
	var notFound *types.NotFound
	var noSuchKey *types.NoSuchKey
	var respErr *smithyhttp.ResponseError
	var apiErr smithy.APIError
	switch {
	case errors.As(err, &noSuchKey), errors.As(err, &notFound):
		return ErrObjectNotFound
	case errors.As(err, &respErr) && respErr.HTTPStatusCode() == http.StatusNotFound:
		return ErrObjectNotFound
	case errors.As(err, &respErr) && (respErr.HTTPStatusCode() == http.StatusForbidden || respErr.HTTPStatusCode() == http.StatusUnauthorized):
		return fmt.Errorf("%w: %s status %d", ErrStorageForbidden, op, respErr.HTTPStatusCode())
	case errors.As(err, &apiErr) && (apiErr.ErrorCode() == "AccessDenied" || apiErr.ErrorCode() == "InvalidAccessKeyId" || apiErr.ErrorCode() == "SignatureDoesNotMatch"):
		return fmt.Errorf("%w: %s (%s)", ErrStorageForbidden, op, apiErr.ErrorCode())
	default:
		return fmt.Errorf("storage %s: %w", op, err)
	}
}

// ValidateCategory validates one of the supported payment-assets prefixes.
func ValidateCategory(category string) error {
	if !slices.Contains(allowedCategories, category) {
		return fmt.Errorf("must be one of %s", strings.Join(allowedCategories, ", "))
	}
	return nil
}

// ValidateResourceID prevents path traversal and unsafe key characters in resource IDs.
func ValidateResourceID(id string) error {
	if !resourceIDPattern.MatchString(id) || strings.Contains(id, "..") {
		return errors.New("must be 1-128 alphanumeric, underscore, or hyphen characters")
	}
	return nil
}

// SanitizeFilename validates a user-supplied filename and returns a safe single
// filename (no path components) and its lowercase extension.
func SanitizeFilename(name string) (clean string, ext string, err error) {
	if name == "" || len(name) > 200 {
		return "", "", errors.New("filename must be 1 to 200 characters")
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.ContainsRune(name, '\x00') {
		return "", "", errors.New("filename contains invalid path characters")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '"' {
			return "", "", errors.New("filename contains invalid characters")
		}
	}
	base := path.Base(name)
	if base == "." || base == ".." || base != name {
		return "", "", errors.New("filename must not contain path segments")
	}
	ext = strings.ToLower(path.Ext(base))
	if ext == "" {
		return "", "", errors.New("filename must include a supported extension")
	}
	return base, ext, nil
}

// ValidateAsset checks category, resource ID, filename, extension, MIME type,
// size limits, and (when sniff is provided) actual content magic bytes.
func ValidateAsset(
	category, resourceID, filename, declaredType string, size int64, sniff []byte, maxBytes int64,
) (normalizedType, cleanName, ext string, err error) {
	var v apperr.ValidationError
	if err := ValidateCategory(category); err != nil {
		v.Add("category", err.Error())
	}
	if err := ValidateResourceID(resourceID); err != nil {
		v.Add("resource_id", err.Error())
	}
	cleanName, ext, err = SanitizeFilename(filename)
	if err != nil {
		v.Add("filename", err.Error())
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if size <= 0 || size > maxBytes {
		v.Add("size_bytes", fmt.Sprintf("must be between 1 and %d bytes", maxBytes))
	}

	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(declaredType))
	if err != nil || mediaType == "" {
		v.Add("content_type", "must be a valid MIME type")
	} else {
		mediaType = strings.ToLower(mediaType)
		exts, ok := allowedTypes[mediaType]
		if !ok {
			v.Add("content_type", "unsupported MIME type")
		} else if ext != "" && !slices.Contains(exts, ext) {
			v.Add("filename", fmt.Sprintf("extension %s does not match content_type %s", ext, mediaType))
		} else if len(sniff) > 0 && !sniffMatches(mediaType, sniff) {
			v.Add("file", "file contents do not match declared content_type")
		}
	}
	if err := v.Err(); err != nil {
		return "", "", "", err
	}
	return mediaType, cleanName, ext, nil
}

func sniffMatches(declared string, sniff []byte) bool {
	detected, _, _ := mime.ParseMediaType(http.DetectContentType(sniff))
	detected = strings.ToLower(detected)
	switch declared {
	case "application/pdf", "image/png", "image/jpeg", "image/webp":
		return detected == declared
	case "text/plain", "text/csv", "application/json":
		return detected == "text/plain"
	default:
		return false
	}
}

// BuildObjectKey generates a collision-resistant key under the validated
// category/resource_id prefix.
func BuildObjectKey(category, resourceID, ext string) (string, error) {
	if err := ValidateCategory(category); err != nil {
		return "", fmt.Errorf("invalid category: %w", err)
	}
	if err := ValidateResourceID(resourceID); err != nil {
		return "", fmt.Errorf("invalid resource_id: %w", err)
	}
	ext = strings.ToLower(ext)
	if !strings.HasPrefix(ext, ".") || strings.ContainsAny(ext, `/\.`[0:2]) || len(ext) > 10 {
		return "", errors.New("invalid extension")
	}
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	key := path.Join(category, resourceID, id.String()+ext)
	if err := ValidateObjectKey(key); err != nil {
		return "", err
	}
	return key, nil
}

// ValidateObjectKey ensures a stored or requested key strictly matches one of
// the allowed category prefixes and contains no path traversal segments.
func ValidateObjectKey(key string) error {
	if key == "" || strings.HasPrefix(key, "/") || strings.ContainsRune(key, '\\') ||
		strings.Contains(key, "..") || strings.ContainsRune(key, '\x00') {
		return errors.New("storage: invalid object key")
	}
	parts := strings.Split(key, "/")
	if len(parts) != 3 {
		return errors.New("storage: invalid object key structure")
	}
	if err := ValidateCategory(parts[0]); err != nil {
		return err
	}
	if err := ValidateResourceID(parts[1]); err != nil {
		return err
	}
	if parts[2] == "" || strings.HasPrefix(parts[2], ".") {
		return errors.New("storage: invalid object key filename")
	}
	return nil
}
