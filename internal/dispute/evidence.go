package dispute

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ScanResult captures malware screening outcome transparently.
type ScanResult struct {
	Status     string // clean | infected | skipped_unavailable | scan_error
	Engine     string
	ThreatName string
}

// MalwareScanner screens uploaded evidence bytes before submission or acceptance.
type MalwareScanner interface {
	Scan(ctx context.Context, filename, mediaType string, data []byte) (ScanResult, error)
}

// UnavailableScanner honestly records skipped_unavailable when no scanner backend is deployed.
type UnavailableScanner struct{}

func (UnavailableScanner) Scan(_ context.Context, _, _ string, _ []byte) (ScanResult, error) {
	return ScanResult{Status: "skipped_unavailable", Engine: ""}, nil
}

// ClamAVScanner connects to a configured ClamAV clamd TCP endpoint (DISPUTE_CLAMAV_ADDR) using INSTREAM.
type ClamAVScanner struct {
	Addr    string
	Timeout time.Duration
}

func (c ClamAVScanner) Scan(ctx context.Context, _, _ string, data []byte) (ScanResult, error) {
	if strings.TrimSpace(c.Addr) == "" {
		return ScanResult{Status: "skipped_unavailable"}, nil
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", c.Addr)
	if err != nil {
		return ScanResult{Status: "scan_error", Engine: "clamav"}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().UTC().Add(timeout))

	if _, err := conn.Write([]byte("zINSTREAM\x00")); err != nil {
		return ScanResult{Status: "scan_error", Engine: "clamav"}, err
	}
	const chunkMax = 65536
	var lenBuf [4]byte
	for off := 0; off < len(data); off += chunkMax {
		end := min(off+chunkMax, len(data))
		binary.BigEndian.PutUint32(lenBuf[:], uint32(end-off))
		if _, err := conn.Write(lenBuf[:]); err != nil {
			return ScanResult{Status: "scan_error", Engine: "clamav"}, err
		}
		if _, err := conn.Write(data[off:end]); err != nil {
			return ScanResult{Status: "scan_error", Engine: "clamav"}, err
		}
	}
	binary.BigEndian.PutUint32(lenBuf[:], 0)
	if _, err := conn.Write(lenBuf[:]); err != nil {
		return ScanResult{Status: "scan_error", Engine: "clamav"}, err
	}
	resp, err := io.ReadAll(io.LimitReader(conn, 1024))
	if err != nil {
		return ScanResult{Status: "scan_error", Engine: "clamav"}, err
	}
	text := strings.TrimSpace(strings.TrimRight(string(resp), "\x00"))
	if strings.Contains(text, "FOUND") {
		return ScanResult{Status: "infected", Engine: "clamav", ThreatName: text}, nil
	}
	if strings.HasSuffix(text, "OK") {
		return ScanResult{Status: "clean", Engine: "clamav"}, nil
	}
	return ScanResult{Status: "scan_error", Engine: "clamav"}, fmt.Errorf("unexpected clamav response: %q", text)
}

var allowedEvidenceMedia = map[string][]string{
	"application/pdf":  {".pdf"},
	"image/png":        {".png"},
	"image/jpeg":       {".jpg", ".jpeg"},
	"image/webp":       {".webp"},
	"text/plain":       {".txt", ".log"},
	"text/csv":         {".csv"},
	"application/json": {".json"},
}

func validateEvidenceFile(filename, claimedMIME string, data []byte, maxBytes int64) (safeName, canonicalMIME, ext, shaHex string, err error) {
	if maxBytes <= 0 {
		maxBytes = 10 << 20 // 10 MiB default
	}
	if len(data) == 0 {
		return "", "", "", "", fmt.Errorf("%w: empty evidence file", ErrEvidenceValidation)
	}
	if int64(len(data)) > maxBytes {
		return "", "", "", "", fmt.Errorf("%w: file exceeds max allowed size %d bytes", ErrEvidenceValidation, maxBytes)
	}
	if err := rejectsExecutableOrActiveContent(data); err != nil {
		return "", "", "", "", err
	}

	safeName = filepath.Base(strings.TrimSpace(filename))
	safeName = strings.ReplaceAll(safeName, "\x00", "")
	if safeName == "" || safeName == "." || safeName == ".." {
		return "", "", "", "", fmt.Errorf("%w: invalid filename", ErrEvidenceValidation)
	}

	sniffed := strings.ToLower(strings.TrimSpace(http.DetectContentType(data)))
	if i := strings.Index(sniffed, ";"); i >= 0 {
		sniffed = strings.TrimSpace(sniffed[:i])
	}
	claimed := strings.ToLower(strings.TrimSpace(claimedMIME))
	if i := strings.Index(claimed, ";"); i >= 0 {
		claimed = strings.TrimSpace(claimed[:i])
	}

	canonicalMIME, err = resolveVerifiedEvidenceMIME(data, sniffed, claimed, filepath.Ext(safeName))
	if err != nil {
		return "", "", "", "", err
	}
	allowedExts := allowedEvidenceMedia[canonicalMIME]
	ext = strings.ToLower(filepath.Ext(safeName))
	if ext == "" || !containsStr(allowedExts, ext) {
		ext = allowedExts[0]
	}

	sum := sha256.Sum256(data)
	shaHex = hex.EncodeToString(sum[:])
	return safeName, canonicalMIME, ext, shaHex, nil
}

func rejectsExecutableOrActiveContent(data []byte) error {
	if len(data) >= 2 && data[0] == 'M' && data[1] == 'Z' {
		return fmt.Errorf("%w: executable PE binaries are forbidden", ErrEvidenceValidation)
	}
	if len(data) >= 4 && (bytes.HasPrefix(data, []byte{0x7f, 'E', 'L', 'F'}) ||
		bytes.HasPrefix(data, []byte{0xfe, 0xed, 0xfa, 0xce}) ||
		bytes.HasPrefix(data, []byte{0xce, 0xfa, 0xed, 0xfe}) ||
		bytes.HasPrefix(data, []byte{0xfe, 0xed, 0xfa, 0xcf}) ||
		bytes.HasPrefix(data, []byte{0xcf, 0xfa, 0xed, 0xfe})) {
		return fmt.Errorf("%w: native executables are forbidden", ErrEvidenceValidation)
	}
	if bytes.HasPrefix(data, []byte("#!")) {
		return fmt.Errorf("%w: executable scripts are forbidden", ErrEvidenceValidation)
	}
	headLower := strings.ToLower(string(data[:min(len(data), 512)]))
	if strings.Contains(headLower, "<script") || strings.Contains(headLower, "<svg") || strings.Contains(headLower, "<html") {
		return fmt.Errorf("%w: active HTML/SVG/script content is forbidden", ErrEvidenceValidation)
	}
	return nil
}

func resolveVerifiedEvidenceMIME(data []byte, sniffed, claimed, fileExt string) (string, error) {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		if claimed != "" && claimed != "application/pdf" {
			return "", fmt.Errorf("%w: claimed MIME %q disagrees with verified PDF magic bytes", ErrEvidenceValidation, claimed)
		}
		return "application/pdf", nil
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		if claimed != "" && claimed != "image/png" {
			return "", fmt.Errorf("%w: claimed MIME %q disagrees with verified PNG magic bytes", ErrEvidenceValidation, claimed)
		}
		return "image/png", nil
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		if claimed != "" && claimed != "image/jpeg" {
			return "", fmt.Errorf("%w: claimed MIME %q disagrees with verified JPEG magic bytes", ErrEvidenceValidation, claimed)
		}
		return "image/jpeg", nil
	case len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		if claimed != "" && claimed != "image/webp" {
			return "", fmt.Errorf("%w: claimed MIME %q disagrees with verified WEBP magic bytes", ErrEvidenceValidation, claimed)
		}
		return "image/webp", nil
	case sniffed == "text/plain" || strings.HasPrefix(sniffed, "text/"):
		switch claimed {
		case "", "text/plain":
			if strings.EqualFold(fileExt, ".csv") {
				return "text/csv", nil
			}
			if strings.EqualFold(fileExt, ".json") && json.Valid(data) {
				return "application/json", nil
			}
			return "text/plain", nil
		case "text/csv":
			return "text/csv", nil
		case "application/json":
			if !json.Valid(data) {
				return "", fmt.Errorf("%w: invalid JSON content for claimed application/json", ErrEvidenceValidation)
			}
			return "application/json", nil
		}
	}
	return "", fmt.Errorf("%w: unsupported or unrecognized evidence file format (sniffed %s)", ErrEvidenceValidation, sniffed)
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

// RequestEvidenceUploadURL allocates a short-lived private upload reference (never public permanent URLs).
func (s *Service) RequestEvidenceUploadURL(ctx context.Context, actor Actor, disputeID uuid.UUID, req RequestUploadURLInput) (UploadURLResponse, error) {
	if s.storage == nil {
		return UploadURLResponse{}, ErrStorageUnavailable
	}
	if !ValidEvidenceCategory(req.Category) {
		return UploadURLResponse{}, fmt.Errorf("%w: unsupported evidence category %q", ErrEvidenceValidation, req.Category)
	}
	if req.FileSize <= 0 || req.FileSize > s.storage.MaxSizeBytes() {
		return UploadURLResponse{}, fmt.Errorf("%w: file_size must be between 1 and %d bytes", ErrEvidenceValidation, s.storage.MaxSizeBytes())
	}
	mimeLower := strings.ToLower(strings.TrimSpace(req.ContentType))
	exts, ok := allowedEvidenceMedia[mimeLower]
	if !ok {
		return UploadURLResponse{}, fmt.Errorf("%w: unsupported evidence content_type %q", ErrEvidenceValidation, req.ContentType)
	}
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.GetDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		_, err = authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeUploadEvidence)
		return err
	})
	if err != nil {
		return UploadURLResponse{}, err
	}

	versionID := uuid.New()
	key := fmt.Sprintf("disputes/%s/%s%s", disputeID, versionID, exts[0])
	ttl := s.storage.PresignTTL()
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	presigned, _ := s.storage.PresignPut(ctx, key, mimeLower, req.FileSize, ttl)
	return UploadURLResponse{
		UploadURL:   presigned.URL,
		ObjectKey:   key,
		Bucket:      s.storage.Bucket(),
		ExpiresAt:   s.nowUTC().Add(ttl),
		MaxSize:     s.storage.MaxSizeBytes(),
		ContentType: mimeLower,
	}, nil
}

// UploadEvidence validates actual file content, scans for malware, stores bytes privately outside Postgres,
// computes SHA-256 integrity hash, versions drafts without overwriting submitted evidence, and records audit logs.
func (s *Service) UploadEvidence(ctx context.Context, actor Actor, disputeID uuid.UUID, req UploadEvidenceInput) (EvidenceView, error) {
	if s.storage == nil {
		return EvidenceView{}, ErrStorageUnavailable
	}
	if !ValidEvidenceCategory(req.Category) {
		return EvidenceView{}, fmt.Errorf("%w: unsupported evidence category %q", ErrEvidenceValidation, req.Category)
	}
	maxSize := s.storage.MaxSizeBytes()
	safeName, mediaType, ext, shaHex, err := validateEvidenceFile(req.Filename, req.ContentType, req.Data, maxSize)
	if err != nil {
		metricEvidenceOperationsTotal.WithLabelValues("upload", "rejected", "not_scanned").Inc()
		return EvidenceView{}, err
	}
	if exp := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256)); exp != "" && exp != shaHex {
		metricEvidenceOperationsTotal.WithLabelValues("upload", "rejected", "digest_mismatch").Inc()
		return EvidenceView{}, fmt.Errorf("%w: expected_sha256 %s did not match uploaded content digest %s", ErrEvidenceValidation, exp, shaHex)
	}
	metaJSON := []byte(`{}`)
	if len(req.Metadata) > 0 {
		raw, _ := json.Marshal(req.Metadata)
		if err := ValidateNoSensitiveCardData(string(raw)); err != nil {
			return EvidenceView{}, err
		}
		metaJSON = raw
	}

	scanner := s.scanner
	if scanner == nil {
		scanner = UnavailableScanner{}
	}
	scanRes, scanErr := scanner.Scan(ctx, safeName, mediaType, req.Data)
	if scanErr != nil && scanRes.Status == "" {
		scanRes.Status = "scan_error"
	}
	if scanRes.Status == "infected" {
		metricEvidenceOperationsTotal.WithLabelValues("upload", "rejected", "infected").Inc()
		return EvidenceView{}, fmt.Errorf("%w (%s)", ErrEvidenceInfected, scanRes.ThreatName)
	}

	versionID := uuid.New()
	objKey := fmt.Sprintf("disputes/%s/%s%s", disputeID, versionID, ext)
	if err := s.storage.Put(ctx, objKey, mediaType, bytes.NewReader(req.Data), int64(len(req.Data)), map[string]string{
		"dispute_id": disputeID.String(),
		"sha256":     shaHex,
	}); err != nil {
		return EvidenceView{}, fmt.Errorf("store private evidence: %w", err)
	}

	var evidenceID uuid.UUID
	var action string = "upload"
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeUploadEvidence)
		if err != nil {
			return err
		}

		var evRow walletdb.DisputeEvidence
		if req.EvidenceID != nil && *req.EvidenceID != uuid.Nil {
			action = "replace"
			existing, err := q.LockDisputeEvidenceByID(ctx, *req.EvidenceID)
			if errors.Is(err, pgx.ErrNoRows) || existing.DisputeID != disputeID {
				return ErrEvidenceNotFound
			}
			if err != nil {
				return err
			}
			if existing.Locked || existing.ReviewStatus == "submitted" {
				return ErrEvidenceLocked
			}
			if existing.Status == "deleted" {
				return ErrEvidenceNotFound
			}
			evRow, err = q.IncrementDisputeEvidenceVersion(ctx, existing.ID)
			if err != nil {
				return err
			}
		} else {
			evRow, err = q.CreateDisputeEvidence(ctx, walletdb.CreateDisputeEvidenceParams{
				DisputeID:        disputeID,
				MerchantID:       d.MerchantID,
				EvidenceCategory: req.Category,
				CreatedBy:        actor.UserID.String(),
			})
			if err != nil {
				return err
			}
		}
		evidenceID = evRow.ID

		verRow, err := q.InsertDisputeEvidenceVersion(ctx, walletdb.InsertDisputeEvidenceVersionParams{
			DisputeID:         disputeID,
			EvidenceID:        evRow.ID,
			MerchantID:        d.MerchantID,
			Version:           evRow.CurrentVersion,
			OriginalFilename:  safeName,
			MediaType:         mediaType,
			FileSize:          int64(len(req.Data)),
			StorageBucket:     s.storage.Bucket(),
			StorageKey:        objKey,
			ContentSha256:     shaHex,
			MalwareScanStatus: scanRes.Status,
			MalwareScanEngine: scanRes.Engine,
			UploadedBy:        actor.UserID.String(),
			Metadata:          metaJSON,
		})
		if err != nil {
			return err
		}

		if _, err := q.AppendDisputeEvidenceAccessLog(ctx, walletdb.AppendDisputeEvidenceAccessLogParams{
			EvidenceID:        evRow.ID,
			EvidenceVersionID: verRow.ID,
			DisputeID:         disputeID,
			MerchantID:        d.MerchantID,
			ActorID:           actor.UserID.String(),
			ActorRole:         roleLabel,
			Action:            action,
			Reason:            fmt.Sprintf("uploaded %s v%d (%s)", req.Category, evRow.CurrentVersion, mediaType),
			CorrelationID:     actor.CorrelationID,
		}); err != nil {
			return err
		}

		if Status(d.Status) == StatusEvidenceRequired || Status(d.Status) == StatusNeedsInformation {
			if _, err := s.transitionDisputeLockedTx(ctx, q, d, StatusEvidenceInProgress, SourceInternalReview, "merchant", actor.UserID.String(), roleLabel, "evidence uploaded"); err != nil {
				return err
			}
		}
		return enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeEvidenceUploaded, d, &actor.UserID, "evidence uploaded", actor.CorrelationID, "")
	})
	if err != nil {
		// Clean up unreferenced storage object if DB transaction failed.
		_ = s.storage.Delete(ctx, objKey)
		return EvidenceView{}, err
	}
	metricEvidenceOperationsTotal.WithLabelValues(action, "stored", scanRes.Status).Inc()
	return s.GetEvidence(ctx, actor, disputeID, evidenceID)
}

// ReviewEvidence allows an authorized reviewer to approve or reject a draft evidence item.
func (s *Service) ReviewEvidence(ctx context.Context, actor Actor, disputeID, evidenceID uuid.UUID, req ReviewEvidenceInput) (EvidenceView, error) {
	status := strings.ToLower(strings.TrimSpace(req.ReviewStatus))
	if status != "approved" && status != "rejected" {
		return EvidenceView{}, fmt.Errorf("%w: review_status must be approved or rejected", ErrEvidenceValidation)
	}
	if err := ValidateNoSensitiveCardData(req.Notes); err != nil {
		return EvidenceView{}, err
	}
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeReviewEvidence)
		if err != nil {
			return err
		}
		ev, err := q.LockDisputeEvidenceByID(ctx, evidenceID)
		if errors.Is(err, pgx.ErrNoRows) || ev.DisputeID != disputeID || ev.Status == "deleted" {
			return ErrEvidenceNotFound
		}
		if err != nil {
			return err
		}
		if ev.Locked || ev.ReviewStatus == "submitted" {
			return ErrEvidenceLocked
		}
		if _, err := q.ReviewDisputeEvidence(ctx, walletdb.ReviewDisputeEvidenceParams{
			ReviewStatus: status,
			ReviewedBy:   &actor.UserID,
			ReviewNotes:  strings.TrimSpace(req.Notes),
			ID:           evidenceID,
		}); err != nil {
			return err
		}
		_, err = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.evidence.reviewed", d.Status, d.Status, "reviewer", actor.UserID.String(), roleLabel, status, map[string]any{"evidence_id": evidenceID}, actor.CorrelationID)
		if err != nil {
			return err
		}
		return enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeEvidenceReviewed, d, &actor.UserID, status, actor.CorrelationID, "")
	})
	if err != nil {
		return EvidenceView{}, err
	}
	metricEvidenceOperationsTotal.WithLabelValues("review", status, "").Inc()
	return s.GetEvidence(ctx, actor, disputeID, evidenceID)
}

// GetEvidence returns metadata & immutable versions for one evidence item while auditing access.
func (s *Service) GetEvidence(ctx context.Context, actor Actor, disputeID, evidenceID uuid.UUID) (EvidenceView, error) {
	var view EvidenceView
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.GetDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeRead)
		if err != nil {
			return err
		}
		ev, err := q.GetDisputeEvidenceByID(ctx, evidenceID)
		if errors.Is(err, pgx.ErrNoRows) || ev.DisputeID != disputeID {
			return ErrEvidenceNotFound
		}
		if err != nil {
			return err
		}
		vers, err := q.ListDisputeEvidenceVersionsByDispute(ctx, disputeID)
		if err != nil {
			return err
		}
		view = mapEvidenceView(ev, vers)
		if len(view.Versions) > 0 {
			latest := view.Versions[len(view.Versions)-1]
			_, _ = q.AppendDisputeEvidenceAccessLog(ctx, walletdb.AppendDisputeEvidenceAccessLogParams{
				EvidenceID:        ev.ID,
				EvidenceVersionID: latest.ID,
				DisputeID:         disputeID,
				MerchantID:        d.MerchantID,
				ActorID:           actor.UserID.String(),
				ActorRole:         roleLabel,
				Action:            "view_metadata",
				CorrelationID:     actor.CorrelationID,
			})
		}
		return nil
	})
	return view, err
}

// AuthorizeEvidenceDownload issues a short-lived signed URL (never public permanent) and writes an audit access record.
func (s *Service) AuthorizeEvidenceDownload(ctx context.Context, actor Actor, disputeID, evidenceID uuid.UUID) (EvidenceAccessResponse, []byte, error) {
	if s.storage == nil {
		return EvidenceAccessResponse{}, nil, ErrStorageUnavailable
	}
	var resp EvidenceAccessResponse
	var storageKey string
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.GetDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeRead)
		if err != nil {
			return err
		}
		ev, err := q.GetDisputeEvidenceByID(ctx, evidenceID)
		if errors.Is(err, pgx.ErrNoRows) || ev.DisputeID != disputeID || (ev.Status == "deleted" && !ev.Locked) {
			return ErrEvidenceNotFound
		}
		if err != nil {
			return err
		}
		vers, err := q.ListDisputeEvidenceVersionsByDispute(ctx, disputeID)
		if err != nil {
			return err
		}
		var latest *walletdb.DisputeEvidenceVersion
		for i := range vers {
			if vers[i].EvidenceID == evidenceID && vers[i].Version == ev.CurrentVersion {
				latest = &vers[i]
				break
			}
		}
		if latest == nil {
			return ErrEvidenceNotFound
		}
		storageKey = latest.StorageKey
		ttl := s.storage.PresignTTL()
		if ttl <= 0 {
			ttl = 5 * time.Minute
		}
		signed, _ := s.storage.PresignGet(ctx, latest.StorageKey, latest.OriginalFilename, ttl)
		_, _ = q.AppendDisputeEvidenceAccessLog(ctx, walletdb.AppendDisputeEvidenceAccessLogParams{
			EvidenceID:        ev.ID,
			EvidenceVersionID: latest.ID,
			DisputeID:         disputeID,
			MerchantID:        d.MerchantID,
			ActorID:           actor.UserID.String(),
			ActorRole:         roleLabel,
			Action:            "presign_download",
			CorrelationID:     actor.CorrelationID,
		})
		resp = EvidenceAccessResponse{
			EvidenceID:        ev.ID,
			EvidenceVersionID: latest.ID,
			Filename:          latest.OriginalFilename,
			MediaType:         latest.MediaType,
			FileSize:          latest.FileSize,
			ContentSHA256:     latest.ContentSha256,
			SignedURL:         signed.URL,
			ExpiresAt:         s.nowUTC().Add(ttl),
		}
		return nil
	})
	if err != nil {
		return EvidenceAccessResponse{}, nil, err
	}
	obj, err := s.storage.Get(ctx, storageKey)
	if err != nil {
		return resp, nil, err
	}
	defer obj.Body.Close()
	data, err := io.ReadAll(obj.Body)
	if err != nil {
		return resp, nil, err
	}
	return resp, data, nil
}

// DeleteDraftEvidence marks an unsubmitted draft evidence item deleted and records access history.
// Submitted evidence (locked == true) can NEVER be deleted or silently overwritten.
func (s *Service) DeleteDraftEvidence(ctx context.Context, actor Actor, disputeID, evidenceID uuid.UUID, reason string) error {
	return s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeUploadEvidence)
		if err != nil {
			return err
		}
		ev, err := q.LockDisputeEvidenceByID(ctx, evidenceID)
		if errors.Is(err, pgx.ErrNoRows) || ev.DisputeID != disputeID || ev.Status == "deleted" {
			return ErrEvidenceNotFound
		}
		if err != nil {
			return err
		}
		if ev.Locked || ev.ReviewStatus == "submitted" {
			return ErrEvidenceLocked
		}
		if _, err := tx.Exec(ctx, `
			UPDATE dispute_evidence SET status = 'deleted', deleted_at = now(), updated_at = now() WHERE id = $1
		`, evidenceID); err != nil {
			return err
		}
		vers, _ := q.ListDisputeEvidenceVersionsByDispute(ctx, disputeID)
		for i := len(vers) - 1; i >= 0; i-- {
			if vers[i].EvidenceID == evidenceID {
				_, _ = q.AppendDisputeEvidenceAccessLog(ctx, walletdb.AppendDisputeEvidenceAccessLogParams{
					EvidenceID:        ev.ID,
					EvidenceVersionID: vers[i].ID,
					DisputeID:         disputeID,
					MerchantID:        d.MerchantID,
					ActorID:           actor.UserID.String(),
					ActorRole:         roleLabel,
					Action:            "delete_request",
					Reason:            strings.TrimSpace(reason),
					CorrelationID:     actor.CorrelationID,
				})
				break
			}
		}
		return nil
	})
}
