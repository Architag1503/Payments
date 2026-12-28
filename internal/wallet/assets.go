package wallet

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/storage"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// ErrAssetNotFound is returned when an asset does not exist or belongs to another user.
	ErrAssetNotFound = fmt.Errorf("asset %w", apperr.ErrNotFound)
	// ErrAssetNotReady is returned when trying to download an asset before upload completes.
	ErrAssetNotReady = apperr.NewRule("asset_not_ready", "asset upload is not ready")
	// ErrStorageDisabled is returned when Neon Object Storage is not configured.
	ErrStorageDisabled = httpx.NewError(503, "storage_unavailable", "object storage is not configured")
)

// Asset is the public metadata view of a stored payment asset. Storage credentials
// are never included.
type Asset struct {
	ID          uuid.UUID  `json:"id"`
	OwnerID     uuid.UUID  `json:"owner_id"`
	Category    string     `json:"category"`
	ResourceID  string     `json:"resource_id"`
	Bucket      string     `json:"bucket"`
	ObjectKey   string     `json:"object_key"`
	Filename    string     `json:"filename"`
	ContentType string     `json:"content_type"`
	SizeBytes   int64      `json:"size_bytes"`
	SHA256      string     `json:"sha256,omitempty"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	UploadedAt  *time.Time `json:"uploaded_at,omitempty"`
}

func toAsset(row walletdb.PaymentAsset) Asset {
	var uploaded *time.Time
	if row.UploadedAt.Valid {
		t := row.UploadedAt.Time
		uploaded = &t
	}
	return Asset{
		ID:          row.ID,
		OwnerID:     row.OwnerID,
		Category:    row.Category,
		ResourceID:  row.ResourceID,
		Bucket:      row.Bucket,
		ObjectKey:   row.ObjectKey,
		Filename:    row.Filename,
		ContentType: row.ContentType,
		SizeBytes:   row.SizeBytes,
		SHA256:      row.Sha256,
		Status:      row.Status,
		CreatedAt:   row.CreatedAt,
		UploadedAt:  uploaded,
	}
}

// UploadAssetInput holds inputs for a direct backend-authorized upload.
type UploadAssetInput struct {
	Category    string
	ResourceID  string
	Filename    string
	ContentType string
	Body        io.Reader
}

// PresignUploadInput holds inputs for requesting a short-lived direct PUT URL.
type PresignUploadInput struct {
	Category    string `json:"category"`
	ResourceID  string `json:"resource_id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
}

// PresignedUpload carries a pending asset record and its short-lived upload URL.
type PresignedUpload struct {
	Asset     Asset     `json:"asset"`
	UploadURL string    `json:"upload_url"`
	Method    string    `json:"method"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PresignedDownload carries a short-lived download URL for an authorized asset.
type PresignedDownload struct {
	AssetID     uuid.UUID `json:"asset_id"`
	DownloadURL string    `json:"download_url"`
	Method      string    `json:"method"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// AssetService manages private payment asset metadata in PostgreSQL and object
// bytes in Neon Object Storage.
type AssetService struct {
	q     *walletdb.Queries
	store storage.Store
}

// NewAssetService returns an AssetService backed by pool and store.
// store may be nil when object storage is disabled in local development.
func NewAssetService(pool *pgxpool.Pool, store storage.Store) *AssetService {
	return &AssetService{q: walletdb.New(pool), store: store}
}

func (s *AssetService) maxBytes() int64 {
	if s.store != nil && s.store.MaxSizeBytes() > 0 {
		return s.store.MaxSizeBytes()
	}
	return storage.DefaultMaxBytes
}

func (s *AssetService) requireStore() (storage.Store, error) {
	if s.store == nil {
		return nil, ErrStorageDisabled
	}
	return s.store, nil
}

// Upload validates, persists pending metadata, uploads to the private bucket,
// and marks the record ready. If PostgreSQL fails after S3 upload, the object
// is deleted to prevent orphaned storage objects.
func (s *AssetService) Upload(ctx context.Context, ownerID uuid.UUID, in UploadAssetInput) (Asset, error) {
	store, err := s.requireStore()
	if err != nil {
		return Asset{}, err
	}
	if ownerID == uuid.Nil {
		return Asset{}, apperr.ErrUnauthenticated
	}
	if in.Body == nil {
		var v apperr.ValidationError
		v.Add("file", "must not be empty")
		return Asset{}, v.Err()
	}

	maxBytes := s.maxBytes()
	data, err := io.ReadAll(io.LimitReader(in.Body, maxBytes+1))
	if err != nil {
		return Asset{}, fmt.Errorf("read upload: %w", err)
	}
	if int64(len(data)) > maxBytes {
		var v apperr.ValidationError
		v.Add("file", fmt.Sprintf("must be at most %d bytes", maxBytes))
		return Asset{}, v.Err()
	}

	sniffLen := min(len(data), 512)
	ct, cleanName, ext, err := storage.ValidateAsset(
		in.Category, in.ResourceID, in.Filename, in.ContentType, int64(len(data)), data[:sniffLen], maxBytes,
	)
	if err != nil {
		return Asset{}, err
	}

	key, err := storage.BuildObjectKey(in.Category, in.ResourceID, ext)
	if err != nil {
		return Asset{}, err
	}
	assetID := uuid.Must(uuid.NewV7())
	row, err := s.q.CreateAsset(ctx, walletdb.CreateAssetParams{
		ID:          assetID,
		OwnerID:     ownerID,
		Category:    in.Category,
		ResourceID:  in.ResourceID,
		Bucket:      store.Bucket(),
		ObjectKey:   key,
		Filename:    cleanName,
		ContentType: ct,
		SizeBytes:   int64(len(data)),
	})
	if err != nil {
		return Asset{}, fmt.Errorf("create asset record: %w", err)
	}

	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])

	err = store.Put(ctx, key, ct, bytes.NewReader(data), int64(len(data)), map[string]string{
		"asset_id": assetID.String(),
		"owner_id": ownerID.String(),
		"category": in.Category,
	})
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = s.q.MarkAssetFailed(cleanupCtx, assetID)
		return Asset{}, fmt.Errorf("upload object: %w", err)
	}

	readyRow, err := s.q.MarkAssetReady(ctx, walletdb.MarkAssetReadyParams{
		ID:      row.ID,
		Sha256:  shaHex,
		OwnerID: ownerID,
	})
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if delErr := store.Delete(cleanupCtx, key); delErr != nil {
			slog.WarnContext(ctx, "failed to clean up orphaned object after db error",
				"asset_id", assetID, "key", key, "err", delErr)
		}
		_ = s.q.MarkAssetFailed(cleanupCtx, assetID)
		return Asset{}, fmt.Errorf("finalize asset record: %w", err)
	}
	return toAsset(readyRow), nil
}

// CreatePresignedUpload validates inputs, records a pending asset in Postgres,
// and returns a short-lived presigned PUT URL for direct upload.
func (s *AssetService) CreatePresignedUpload(
	ctx context.Context, ownerID uuid.UUID, in PresignUploadInput,
) (PresignedUpload, error) {
	store, err := s.requireStore()
	if err != nil {
		return PresignedUpload{}, err
	}
	if ownerID == uuid.Nil {
		return PresignedUpload{}, apperr.ErrUnauthenticated
	}

	maxBytes := s.maxBytes()
	ct, cleanName, ext, err := storage.ValidateAsset(
		in.Category, in.ResourceID, in.Filename, in.ContentType, in.SizeBytes, nil, maxBytes,
	)
	if err != nil {
		return PresignedUpload{}, err
	}

	key, err := storage.BuildObjectKey(in.Category, in.ResourceID, ext)
	if err != nil {
		return PresignedUpload{}, err
	}
	assetID := uuid.Must(uuid.NewV7())
	row, err := s.q.CreateAsset(ctx, walletdb.CreateAssetParams{
		ID:          assetID,
		OwnerID:     ownerID,
		Category:    in.Category,
		ResourceID:  in.ResourceID,
		Bucket:      store.Bucket(),
		ObjectKey:   key,
		Filename:    cleanName,
		ContentType: ct,
		SizeBytes:   in.SizeBytes,
	})
	if err != nil {
		return PresignedUpload{}, fmt.Errorf("create pending asset: %w", err)
	}

	signed, err := store.PresignPut(ctx, key, ct, in.SizeBytes, store.PresignTTL())
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = s.q.MarkAssetFailed(cleanupCtx, assetID)
		return PresignedUpload{}, err
	}
	return PresignedUpload{
		Asset:     toAsset(row),
		UploadURL: signed.URL,
		Method:    signed.Method,
		ExpiresAt: signed.ExpiresAt,
	}, nil
}

// CompleteUpload verifies the presigned upload landed in Neon Object Storage
// with the expected size before marking the metadata record ready.
func (s *AssetService) CompleteUpload(ctx context.Context, ownerID, assetID uuid.UUID) (Asset, error) {
	store, err := s.requireStore()
	if err != nil {
		return Asset{}, err
	}
	row, err := s.ownedRow(ctx, ownerID, assetID)
	if err != nil {
		return Asset{}, err
	}
	if row.Status == "ready" {
		return toAsset(row), nil
	}
	if row.Status != "pending" {
		return Asset{}, ErrAssetNotFound
	}

	info, err := store.Head(ctx, row.ObjectKey)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotFound) {
			return Asset{}, ErrAssetNotReady
		}
		return Asset{}, err
	}
	if info.ContentLength != row.SizeBytes {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = store.Delete(cleanupCtx, row.ObjectKey)
		_ = s.q.MarkAssetFailed(cleanupCtx, row.ID)
		var v apperr.ValidationError
		v.Add("size_bytes", "uploaded object size does not match declared size")
		return Asset{}, v.Err()
	}

	readyRow, err := s.q.MarkAssetReady(ctx, walletdb.MarkAssetReadyParams{
		ID:      row.ID,
		Sha256:  "",
		OwnerID: ownerID,
	})
	if err != nil {
		return Asset{}, fmt.Errorf("mark asset ready: %w", err)
	}
	return toAsset(readyRow), nil
}

// Get returns asset metadata only to its owning user.
func (s *AssetService) Get(ctx context.Context, ownerID, assetID uuid.UUID) (Asset, error) {
	row, err := s.ownedRow(ctx, ownerID, assetID)
	if err != nil {
		return Asset{}, err
	}
	return toAsset(row), nil
}

// PresignedDownloadURL issues a short-lived GET URL for a ready asset owned by ownerID.
func (s *AssetService) PresignedDownloadURL(ctx context.Context, ownerID, assetID uuid.UUID) (PresignedDownload, error) {
	store, err := s.requireStore()
	if err != nil {
		return PresignedDownload{}, err
	}
	row, err := s.ownedRow(ctx, ownerID, assetID)
	if err != nil {
		return PresignedDownload{}, err
	}
	if row.Status != "ready" {
		return PresignedDownload{}, ErrAssetNotReady
	}
	signed, err := store.PresignGet(ctx, row.ObjectKey, row.Filename, store.PresignTTL())
	if err != nil {
		return PresignedDownload{}, err
	}
	return PresignedDownload{
		AssetID:     row.ID,
		DownloadURL: signed.URL,
		Method:      signed.Method,
		ExpiresAt:   signed.ExpiresAt,
	}, nil
}

// Download streams an authorized asset directly from Neon Object Storage.
func (s *AssetService) Download(ctx context.Context, ownerID, assetID uuid.UUID) (Asset, *storage.Object, error) {
	store, err := s.requireStore()
	if err != nil {
		return Asset{}, nil, err
	}
	row, err := s.ownedRow(ctx, ownerID, assetID)
	if err != nil {
		return Asset{}, nil, err
	}
	if row.Status != "ready" {
		return Asset{}, nil, ErrAssetNotReady
	}
	obj, err := store.Get(ctx, row.ObjectKey)
	if err != nil {
		return Asset{}, nil, err
	}
	return toAsset(row), obj, nil
}

// Delete removes the object from Neon Object Storage and marks its metadata deleted.
func (s *AssetService) Delete(ctx context.Context, ownerID, assetID uuid.UUID) error {
	store, err := s.requireStore()
	if err != nil {
		return err
	}
	row, err := s.ownedRow(ctx, ownerID, assetID)
	if err != nil {
		return err
	}
	if err := store.Delete(ctx, row.ObjectKey); err != nil {
		return err
	}
	if _, err := s.q.MarkAssetDeleted(ctx, walletdb.MarkAssetDeletedParams{
		ID:      row.ID,
		OwnerID: ownerID,
	}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("mark asset deleted: %w", err)
	}
	return nil
}

func (s *AssetService) ownedRow(ctx context.Context, ownerID, assetID uuid.UUID) (walletdb.PaymentAsset, error) {
	if ownerID == uuid.Nil {
		return walletdb.PaymentAsset{}, ErrAssetNotFound
	}
	row, err := s.q.GetAsset(ctx, assetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return walletdb.PaymentAsset{}, ErrAssetNotFound
	}
	if err != nil {
		return walletdb.PaymentAsset{}, fmt.Errorf("get asset %s: %w", assetID, err)
	}
	if row.OwnerID != ownerID || row.Status == "failed" {
		return walletdb.PaymentAsset{}, ErrAssetNotFound
	}
	return row, nil
}
