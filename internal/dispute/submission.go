package dispute

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type packageManifestEntry struct {
	EvidenceID    uuid.UUID `json:"evidence_id"`
	VersionID     uuid.UUID `json:"version_id"`
	Version       int32     `json:"version"`
	Category      string    `json:"category"`
	Filename      string    `json:"filename"`
	MediaType     string    `json:"media_type"`
	FileSize      int64     `json:"file_size"`
	ContentSHA256 string    `json:"content_sha256"`
}

type packageManifest struct {
	DisputeID        uuid.UUID              `json:"dispute_id"`
	PackageVersion   int32                  `json:"package_version"`
	SummaryStatement string                 `json:"summary_statement"`
	Files            []packageManifestEntry `json:"files"`
}

// AssembleSubmissionPackage builds an immutable versioned evidence package manifest with deterministic SHA-256 digest.
// Never overwrites already-submitted packages; creates package_version + 1 when revising.
func (s *Service) AssembleSubmissionPackage(ctx context.Context, actor Actor, disputeID uuid.UUID, req AssemblePackageInput) (PackageView, error) {
	if len(req.EvidenceIDs) == 0 && strings.TrimSpace(req.SummaryStatement) == "" {
		return PackageView{}, fmt.Errorf("%w: at least one evidence_id or summary_statement is required", ErrEvidenceValidation)
	}
	if err := ValidateNoSensitiveCardData(req.SummaryStatement); err != nil {
		return PackageView{}, err
	}

	var pkgRow walletdb.DisputeSubmissionPackage
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeManageWorkflow)
		if err != nil {
			return err
		}

		// Supersede older draft/ready packages cleanly; submitted packages are preserved forever.
		if _, err := tx.Exec(ctx, `
			UPDATE dispute_submission_packages
			SET status = 'SUPERSEDED', updated_at = now()
			WHERE dispute_id = $1 AND status IN ('DRAFT', 'READY') AND locked = false
		`, disputeID); err != nil {
			return err
		}

		allEv, err := q.ListDisputeEvidenceByDispute(ctx, disputeID)
		if err != nil {
			return err
		}
		evMap := make(map[uuid.UUID]walletdb.DisputeEvidence, len(allEv))
		for _, ev := range allEv {
			evMap[ev.ID] = ev
		}
		allVers, err := q.ListDisputeEvidenceVersionsByDispute(ctx, disputeID)
		if err != nil {
			return err
		}
		verByKey := make(map[string]walletdb.DisputeEvidenceVersion, len(allVers))
		for _, v := range allVers {
			verByKey[fmt.Sprintf("%s:%d", v.EvidenceID, v.Version)] = v
		}

		seen := make(map[uuid.UUID]struct{}, len(req.EvidenceIDs))
		verIDs := make([]uuid.UUID, 0, len(req.EvidenceIDs))
		entries := make([]packageManifestEntry, 0, len(req.EvidenceIDs))
		for _, eid := range req.EvidenceIDs {
			if _, ok := seen[eid]; ok {
				continue
			}
			seen[eid] = struct{}{}
			ev, ok := evMap[eid]
			if !ok || ev.Status == "deleted" {
				return fmt.Errorf("%w: evidence %s missing or deleted", ErrEvidenceNotFound, eid)
			}
			if ev.ReviewStatus == "rejected" {
				return fmt.Errorf("%w: evidence %s was rejected in review", ErrEvidenceValidation, eid)
			}
			ver, ok := verByKey[fmt.Sprintf("%s:%d", ev.ID, ev.CurrentVersion)]
			if !ok {
				return ErrEvidenceNotFound
			}
			if ver.MalwareScanStatus == "infected" {
				return ErrEvidenceInfected
			}
			verIDs = append(verIDs, ver.ID)
			entries = append(entries, packageManifestEntry{
				EvidenceID:    ev.ID,
				VersionID:     ver.ID,
				Version:       ver.Version,
				Category:      ev.EvidenceCategory,
				Filename:      ver.OriginalFilename,
				MediaType:     ver.MediaType,
				FileSize:      ver.FileSize,
				ContentSHA256: ver.ContentSha256,
			})
		}

		slices.SortFunc(entries, func(a, b packageManifestEntry) int {
			return strings.Compare(a.VersionID.String(), b.VersionID.String())
		})

		nextVer, err := q.GetNextSubmissionPackageVersion(ctx, disputeID)
		if err != nil {
			return err
		}
		manifest := packageManifest{
			DisputeID:        disputeID,
			PackageVersion:   nextVer,
			SummaryStatement: strings.TrimSpace(req.SummaryStatement),
			Files:            entries,
		}
		manBytes, _ := json.Marshal(manifest)
		sum := sha256.Sum256(manBytes)
		manDigest := hex.EncodeToString(sum[:])

		pkgRow, err = q.CreateSubmissionPackage(ctx, walletdb.CreateSubmissionPackageParams{
			DisputeID:          disputeID,
			MerchantID:         d.MerchantID,
			PackageVersion:     nextVer,
			Manifest:           manBytes,
			ManifestSha256:     manDigest,
			EvidenceVersionIds: verIDs,
			SummaryStatement:   strings.TrimSpace(req.SummaryStatement),
			Status:             "READY",
			Locked:             false,
			CreatedBy:          actor.UserID.String(),
		})
		if err != nil {
			return err
		}
		if Status(d.Status) == StatusEvidenceRequired || Status(d.Status) == StatusEvidenceInProgress || Status(d.Status) == StatusNeedsInformation {
			if _, err := s.transitionDisputeLockedTx(ctx, q, d, StatusReadyForSubmission, SourceInternalReview, "merchant", actor.UserID.String(), roleLabel, "submission package assembled"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return PackageView{}, err
	}
	return mapPackageView(pkgRow), nil
}

// SubmitEvidencePackage validates capabilities, response deadlines, package immutability,
// optional Milestone 7 maker-checker policy gating, and dispatches evidence to the provider adapter.
func (s *Service) SubmitEvidencePackage(
	ctx context.Context,
	actor Actor,
	disputeID uuid.UUID,
	idempotencyKey string,
	req SubmitPackageInput,
) (SubmissionView, error) {
	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 255 {
		return SubmissionView{}, idempotency.ErrKeyRequired
	}

	var (
		subRow      walletdb.DisputeSubmission
		replayed    bool
		gated       *approval.ApprovalRequiredError
		disputeCode string
	)

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		// Check idempotency key first before locking dispute unnecessarily.
		existing, err := q.GetDisputeSubmissionByIdempotencyKey(ctx, idempotencyKey)
		if err == nil {
			if existing.DisputeID != disputeID || existing.PackageID != req.PackageID {
				return ErrIdempotencyConflict
			}
			subRow = existing
			replayed = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeSubmitEvidence)
		if err != nil {
			return err
		}
		if !IsExternal(Category(d.DisputeCategory)) {
			return fmt.Errorf("%w: internal disputes do not submit evidence to external providers", ErrCapabilityUnsupported)
		}
		disputeCode = strings.ToLower(strings.TrimSpace(d.ProviderCode))
		caps, err := s.registryCapabilities(ctx, disputeCode)
		if err != nil {
			return err
		}
		if !req.IsUpdate && !caps.SupportsEvidenceSubmission {
			return ErrCapabilityUnsupported
		}
		if req.IsUpdate && !caps.SupportsEvidenceSubmissionUpdates {
			return provider.ErrEvidenceUpdateNotSupported
		}

		// Deadline enforcement unless provider explicitly allows late submission.
		now := s.nowUTC()
		if d.PrimaryDeadlineAt.Valid && now.After(d.PrimaryDeadlineAt.Time) && !caps.AllowsLateEvidenceSubmission {
			return ErrDeadlineExpired
		}
		if Status(d.Status) == StatusExpired && !caps.AllowsLateEvidenceSubmission {
			return ErrDeadlineExpired
		}

		pkg, err := q.LockSubmissionPackageByID(ctx, req.PackageID)
		if errors.Is(err, pgx.ErrNoRows) || pkg.DisputeID != disputeID {
			return ErrPackageNotFound
		}
		if err != nil {
			return err
		}
		if pkg.Status == "SUPERSEDED" {
			return ErrPackageLocked
		}

		// Block duplicate package submissions even under different idempotency keys.
		if _, err := q.GetDisputeSubmissionByPackageID(ctx, pkg.ID); err == nil {
			return ErrDuplicateSubmission
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		// Evaluate Milestone 7 maker-checker policy (e.g., high-value representment submission).
		if s.approvals != nil && !approval.IsApprovalBypassed(ctx) {
			ar, gateErr := s.approvals.CheckOrGateTx(ctx, tx, q, approval.CheckGateInput{
				MerchantID:     d.MerchantID,
				ActorID:        actor.UserID,
				OperationType:  approval.OpDisputeSubmitEvidence,
				TargetType:     "dispute_package",
				TargetID:       pkg.ID,
				AmountMinor:    d.Amount,
				Currency:       d.Currency,
				RecipientRef:   d.ProviderDisputeRef,
				IdempotencyKey: "dispute-submit:" + idempotencyKey,
				Reason:         "submit dispute evidence package",
				CorrelationID:  actor.CorrelationID,
				CanonicalParams: map[string]any{
					"dispute_id":      disputeID,
					"package_id":      pkg.ID,
					"package_version": pkg.PackageVersion,
					"manifest_sha256": pkg.ManifestSha256,
					"is_update":       req.IsUpdate,
					"scenario":        req.Scenario,
				},
			})
			if gateErr != nil {
				return gateErr
			}
			if ar != nil {
				gated = ar
				_, _ = q.UpdateSubmissionPackageStatus(ctx, walletdb.UpdateSubmissionPackageStatusParams{
					Status:            "PENDING_APPROVAL",
					ApprovalRequestID: &ar.Request.ID,
					Locked:            true,
					ID:                pkg.ID,
				})
				return nil
			}
		}

		// Lock evidence items immediately so draft versions cannot be altered once queued for provider delivery.
		vers, err := q.ListDisputeEvidenceVersionsByIDs(ctx, walletdb.ListDisputeEvidenceVersionsByIDsParams{
			DisputeID:  disputeID,
			VersionIds: pkg.EvidenceVersionIds,
		})
		if err != nil {
			return err
		}
		evIDs := make([]uuid.UUID, 0, len(vers))
		for _, v := range vers {
			if v.MalwareScanStatus == "infected" {
				return ErrEvidenceInfected
			}
			evIDs = append(evIDs, v.EvidenceID)
		}
		if len(evIDs) > 0 {
			if err := q.LockDisputeEvidenceSet(ctx, walletdb.LockDisputeEvidenceSetParams{
				DisputeID:   disputeID,
				EvidenceIds: evIDs,
			}); err != nil {
				return err
			}
		}
		if _, err := q.UpdateSubmissionPackageStatus(ctx, walletdb.UpdateSubmissionPackageStatusParams{
			Status: "SUBMITTING",
			Locked: true,
			ID:     pkg.ID,
		}); err != nil {
			return err
		}

		metaScenario, _ := json.Marshal(map[string]any{
			"is_update": req.IsUpdate,
			"scenario":  strings.TrimSpace(req.Scenario),
		})
		subRow, err = q.CreateDisputeSubmission(ctx, walletdb.CreateDisputeSubmissionParams{
			DisputeID:         disputeID,
			PackageID:         pkg.ID,
			MerchantID:        d.MerchantID,
			ProviderCode:      disputeCode,
			IdempotencyKey:    idempotencyKey,
			Status:            "QUEUED",
			MaxAttempts:       5,
			NextAttemptAt:     now,
			ApprovalRequestID: pkg.ApprovalRequestID,
			CreatedBy:         actor.UserID.String(),
		})
		if err != nil {
			return err
		}
		_, _ = tx.Exec(ctx, `UPDATE dispute_submissions SET response_metadata = $2 WHERE id = $1`, subRow.ID, metaScenario)

		if Status(d.Status) != StatusSubmissionPending {
			if _, err := s.transitionDisputeLockedTx(ctx, q, d, StatusSubmissionPending, SourceInternalReview, "merchant", actor.UserID.String(), roleLabel, "evidence submission queued"); err != nil {
				return err
			}
		}
		_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.submission.queued", d.Status, string(StatusSubmissionPending), "merchant", actor.UserID.String(), roleLabel, "", map[string]any{"submission_id": subRow.ID, "package_id": pkg.ID}, actor.CorrelationID)
		return nil
	})
	if err != nil {
		return SubmissionView{}, err
	}
	if gated != nil {
		return SubmissionView{}, gated
	}
	if replayed {
		return mapSubmissionView(subRow), nil
	}

	// Attempt immediate dispatch outside DB locks; worker recovers transient/timeout outcomes.
	_ = s.dispatchSingleSubmission(ctx, subRow.ID, "inline-"+actor.UserID.String()[:8])
	fresh, err := s.GetSubmission(ctx, actor, disputeID, subRow.ID)
	if err != nil {
		return mapSubmissionView(subRow), nil
	}
	return fresh, nil
}

// GetSubmission retrieves one submission attempt record within tenant/RBAC bounds.
func (s *Service) GetSubmission(ctx context.Context, actor Actor, disputeID, submissionID uuid.UUID) (SubmissionView, error) {
	var sub walletdb.DisputeSubmission
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.GetDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		if _, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeRead); err != nil {
			return err
		}
		sub, err = q.GetDisputeSubmissionByID(ctx, submissionID)
		if errors.Is(err, pgx.ErrNoRows) || sub.DisputeID != disputeID {
			return ErrSubmissionNotFound
		}
		return err
	})
	if err != nil {
		return SubmissionView{}, err
	}
	return mapSubmissionView(sub), nil
}

// ProcessDueSubmissions claims queued, retrying, expired-lease, or UNKNOWN dispute evidence submissions
// using SKIP LOCKED + fencing tokens, verifies upstream state before retrying UNKNOWN timeouts,
// and executes provider calls strictly outside Postgres transactions.
func (s *Service) ProcessDueSubmissions(ctx context.Context, workerID string, batchSize int) (WorkerTickSummary, error) {
	if workerID == "" {
		workerID = "dispute-worker-" + uuid.NewString()[:8]
	}
	if batchSize <= 0 {
		batchSize = 25
	}
	var sum WorkerTickSummary
	now := s.nowUTC()

	// Recover expired leases on crashed SUBMITTING workers cleanly -> UNKNOWN or QUEUED for inspection.
	_ = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		res, err := tx.Exec(ctx, `
			UPDATE dispute_submissions
			SET status = 'UNKNOWN',
			    lease_owner = '',
			    lease_expires_at = NULL,
			    next_attempt_at = $1,
			    error_code = 'worker_lease_expired',
			    error_message = 'worker lease expired mid-submission; verifying upstream status before retry',
			    updated_at = now()
			WHERE status = 'SUBMITTING'
			  AND lease_expires_at IS NOT NULL
			  AND lease_expires_at <= $1
		`, now)
		if err == nil {
			sum.SubmissionsRecovered = int(res.RowsAffected())
		}
		return err
	})

	var dueIDs []uuid.UUID
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		rows, err := tx.Query(ctx, `
			SELECT id
			FROM dispute_submissions
			WHERE status IN ('QUEUED', 'FAILED', 'UNKNOWN')
			  AND next_attempt_at <= $1
			  AND attempt_count < max_attempts
			ORDER BY next_attempt_at ASC, created_at ASC
			FOR UPDATE SKIP LOCKED
			LIMIT $2
		`, now, batchSize)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if scanErr := rows.Scan(&id); scanErr == nil {
				dueIDs = append(dueIDs, id)
			}
		}
		return nil
	})
	if err != nil {
		return sum, err
	}

	for _, id := range dueIDs {
		if err := s.dispatchSingleSubmission(ctx, id, workerID); err == nil {
			sum.SubmissionsProcessed++
		}
	}
	return sum, nil
}

func (s *Service) dispatchSingleSubmission(ctx context.Context, submissionID uuid.UUID, workerOwner string) error {
	if strings.TrimSpace(workerOwner) == "" {
		workerOwner = "worker-" + uuid.NewString()[:8]
	}
	var (
		sub        walletdb.DisputeSubmission
		d          walletdb.Dispute
		pkg        walletdb.DisputeSubmissionPackage
		vers       []walletdb.DisputeEvidenceVersion
		evMap      map[uuid.UUID]walletdb.DisputeEvidence
		fencingTok int64
		wasUnknown bool
		isUpdate   bool
		scenario   string
		claimed    bool
	)
	now := s.nowUTC()
	leaseUntil := now.Add(s.leaseDuration)

	// Step A: Claim short transaction & release DB lock before external provider I/O!
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		locked, err := q.LockDisputeSubmissionByID(ctx, submissionID)
		if err != nil {
			return err
		}
		if locked.Status != "QUEUED" && locked.Status != "FAILED" && locked.Status != "UNKNOWN" {
			return nil
		}
		if locked.Status == "SUBMITTING" && locked.LeaseExpiresAt.Valid && locked.LeaseExpiresAt.Time.After(now) {
			return nil
		}
		if locked.AttemptCount >= locked.MaxAttempts {
			return nil
		}
		wasUnknown = locked.Status == "UNKNOWN"
		d, err = q.GetDisputeByID(ctx, locked.DisputeID)
		if err != nil {
			return err
		}
		pkg, err = q.GetSubmissionPackageByID(ctx, locked.PackageID)
		if err != nil {
			return err
		}
		vers, err = q.ListDisputeEvidenceVersionsByIDs(ctx, walletdb.ListDisputeEvidenceVersionsByIDsParams{
			DisputeID:  d.ID,
			VersionIds: pkg.EvidenceVersionIds,
		})
		if err != nil {
			return err
		}
		evs, _ := q.ListDisputeEvidenceByDispute(ctx, d.ID)
		evMap = make(map[uuid.UUID]walletdb.DisputeEvidence, len(evs))
		for _, ev := range evs {
			evMap[ev.ID] = ev
		}
		var metaMap map[string]any
		_ = json.Unmarshal(locked.ResponseMetadata, &metaMap)
		if b, ok := metaMap["is_update"].(bool); ok {
			isUpdate = b
		}
		if sc, ok := metaMap["scenario"].(string); ok {
			scenario = sc
		}

		fencingTok = locked.FencingToken + 1
		if _, err := tx.Exec(ctx, `
			UPDATE dispute_submissions
			SET status = 'SUBMITTING',
			    lease_owner = $2,
			    lease_expires_at = $3,
			    fencing_token = $4,
			    attempt_count = attempt_count + 1,
			    updated_at = now()
			WHERE id = $1
		`, locked.ID, workerOwner, leaseUntil, fencingTok); err != nil {
			return err
		}
		sub = locked
		claimed = true
		return nil
	})
	if err != nil || !claimed {
		return err
	}

	// Step B: Verify adapter capability & check upstream provider state first if status was UNKNOWN!
	p, ok := s.providers.Get(sub.ProviderCode)
	if !ok {
		return s.finalizeSubmissionError(ctx, sub.ID, fencingTok, "FAILED", "provider_not_found", "configured provider adapter unavailable", false)
	}
	dp, isDisputeProvider := p.(provider.DisputeProvider)
	if !isDisputeProvider {
		return s.finalizeSubmissionError(ctx, sub.ID, fencingTok, "FAILED", "provider_capability_unsupported", "provider adapter does not implement DisputeProvider", false)
	}
	caps, err := s.registryCapabilities(ctx, sub.ProviderCode)
	if err != nil {
		return s.finalizeSubmissionError(ctx, sub.ID, fencingTok, "FAILED", "provider_capability_error", err.Error(), false)
	}

	if wasUnknown && (caps.SupportsDisputeStatusLookup || caps.SupportsDisputeRetrieval) {
		details, getErr := dp.GetDispute(ctx, d.ProviderDisputeRef)
		if getErr == nil {
			if details.Status == provider.DisputeStatusEvidenceSubmitted || details.Status == provider.DisputeStatusUnderReview {
				// Upstream already accepted our earlier submission — reconcile without creating a duplicate submission!
				return s.finalizeSubmissionSuccess(ctx, sub.ID, fencingTok, provider.SubmitEvidenceResult{
					Provider:              sub.ProviderCode,
					ProviderSubmissionRef: "verified_" + d.ProviderDisputeRef,
					Status:                "accepted",
					SubmittedAt:           details.UpdatedAt,
					Simulated:             details.Simulated,
					Metadata:              map[string]any{"verified_after_timeout": true, "upstream_status": details.Status},
				})
			}
		} else {
			return s.finalizeSubmissionError(ctx, sub.ID, fencingTok, "REQUIRES_RECONCILIATION", "lookup_failed", getErr.Error(), false)
		}
	}

	// Step C: Upload individual files if provider requires/supports separate file upload, then submit package.
	fileRefs := make([]provider.EvidenceFileRef, 0, len(vers))
	for _, v := range vers {
		cat := EvOther
		if ev, ok := evMap[v.EvidenceID]; ok {
			cat = ev.EvidenceCategory
		}
		ref := provider.EvidenceFileRef{
			EvidenceID:  v.EvidenceID,
			VersionID:   v.ID,
			Category:    cat,
			Filename:    v.OriginalFilename,
			ContentType: v.MediaType,
			SHA256:      v.ContentSha256,
		}
		if caps.SupportsEvidenceFileUploads && s.storage != nil {
			obj, gErr := s.storage.Get(ctx, v.StorageKey)
			if gErr == nil {
				content, _ := io.ReadAll(obj.Body)
				_ = obj.Body.Close()
				upRes, upErr := dp.UploadEvidenceFile(ctx, provider.EvidenceUploadRequest{
					DisputeID:          d.ID,
					ProviderDisputeRef: d.ProviderDisputeRef,
					EvidenceID:         v.EvidenceID,
					VersionID:          v.ID,
					Category:           cat,
					Filename:           v.OriginalFilename,
					ContentType:        v.MediaType,
					Content:            content,
					SHA256:             v.ContentSha256,
					IdempotencyKey:     fmt.Sprintf("%s:%s", sub.IdempotencyKey, v.ID),
				})
				if upErr != nil {
					_, out, _ := provider.ClassifyError(upErr)
					if out == provider.OutcomeUnknownTimeout {
						return s.finalizeSubmissionError(ctx, sub.ID, fencingTok, "UNKNOWN", "upload_ambiguous_timeout", upErr.Error(), true)
					}
					return s.finalizeSubmissionError(ctx, sub.ID, fencingTok, "FAILED", "evidence_upload_failed", upErr.Error(), provider.IsRetryable(upErr))
				}
				ref.ProviderFileRef = upRes.ProviderFileRef
			}
		}
		fileRefs = append(fileRefs, ref)
	}

	reqPayload := provider.SubmitEvidenceRequest{
		DisputeID:          d.ID,
		PackageID:          pkg.ID,
		PackageVersion:     int(pkg.PackageVersion),
		ManifestDigest:     pkg.ManifestSha256,
		ProviderDisputeRef: d.ProviderDisputeRef,
		IdempotencyKey:     sub.IdempotencyKey,
		SummaryStatement:   pkg.SummaryStatement,
		Files:              fileRefs,
		Scenario:           scenario,
	}

	var res provider.SubmitEvidenceResult
	if isUpdate {
		res, err = dp.UpdateDisputeEvidence(ctx, reqPayload)
	} else {
		res, err = dp.SubmitDisputeEvidence(ctx, reqPayload)
	}
	if err != nil {
		cls, out, _ := provider.ClassifyError(err)
		if out == provider.OutcomeUnknownTimeout {
			return s.finalizeSubmissionError(ctx, sub.ID, fencingTok, "UNKNOWN", "ambiguous_timeout", err.Error(), true)
		}
		if errors.Is(err, provider.ErrDisputeDeadlineExpired) || errors.Is(err, provider.ErrEvidencePackageLocked) {
			return s.finalizeSubmissionError(ctx, sub.ID, fencingTok, "FAILED", "terminal_rejection", err.Error(), false)
		}
		_ = cls
		return s.finalizeSubmissionError(ctx, sub.ID, fencingTok, "FAILED", "provider_submit_error", err.Error(), provider.IsRetryable(err))
	}
	if res.Status == "rejected" {
		return s.finalizeSubmissionError(ctx, sub.ID, fencingTok, "FAILED", res.FailureCode, res.FailureReason, res.Retryable)
	}
	return s.finalizeSubmissionSuccess(ctx, sub.ID, fencingTok, res)
}

func (s *Service) finalizeSubmissionSuccess(ctx context.Context, subID uuid.UUID, expectedFence int64, res provider.SubmitEvidenceResult) error {
	now := s.nowUTC()
	metaBytes, _ := json.Marshal(res.Metadata)
	return s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		sub, err := q.LockDisputeSubmissionByID(ctx, subID)
		if err != nil || sub.FencingToken != expectedFence {
			return nil // Superseded by another lease/worker cleanly.
		}
		if _, err := tx.Exec(ctx, `
			UPDATE dispute_submissions
			SET status = 'SUBMITTED',
			    provider_submission_ref = $2,
			    response_metadata = $3,
			    error_code = '',
			    error_message = '',
			    lease_owner = '',
			    lease_expires_at = NULL,
			    submitted_at = $4,
			    updated_at = now()
			WHERE id = $1
		`, sub.ID, res.ProviderSubmissionRef, metaBytes, now); err != nil {
			return err
		}
		if _, err := q.UpdateSubmissionPackageStatus(ctx, walletdb.UpdateSubmissionPackageStatusParams{
			Status:      "SUBMITTED",
			Locked:      true,
			SubmittedAt: pgTimestampOrNull(&now),
			ID:          sub.PackageID,
		}); err != nil {
			return err
		}
		_ = q.MarkDisputeDeadlinesSatisfied(ctx, sub.DisputeID)

		d, err := q.LockDisputeByID(ctx, sub.DisputeID)
		if err != nil {
			return err
		}
		if !IsOutcomeTerminal(Status(d.Status)) {
			if _, err := s.transitionDisputeLockedTx(ctx, q, d, StatusSubmitted, SourceInternalReview, "provider", sub.ProviderCode, "", fmt.Sprintf("evidence package submitted (ref=%s)", res.ProviderSubmissionRef)); err != nil {
				return err
			}
		}
		if err := audit.Record(ctx, tx, audit.Event{
			Actor:  sub.CreatedBy,
			Action: "dispute.evidence.submitted",
			Target: d.ID.String(),
			Details: map[string]any{
				"provider":                sub.ProviderCode,
				"provider_submission_ref": res.ProviderSubmissionRef,
				"simulated":               res.Simulated,
			},
		}); err != nil {
			return err
		}
		metricSubmissionTotal.WithLabelValues(sub.ProviderCode, "submitted").Inc()
		return enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeEvidenceSubmitted, d, nil, res.ProviderSubmissionRef, "", "")
	})
}

func (s *Service) finalizeSubmissionError(ctx context.Context, subID uuid.UUID, expectedFence int64, status, code, msg string, retryable bool) error {
	now := s.nowUTC()
	nextTry := now.Add(30 * time.Second)
	return s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		sub, err := q.LockDisputeSubmissionByID(ctx, subID)
		if err != nil || sub.FencingToken != expectedFence {
			return nil
		}
		maxAtt := sub.MaxAttempts
		if !retryable && status != "UNKNOWN" {
			maxAtt = sub.AttemptCount // Prevent blind retries on terminal rejection.
		}
		if _, err := tx.Exec(ctx, `
			UPDATE dispute_submissions
			SET status = $2,
			    error_code = $3,
			    error_message = $4,
			    max_attempts = $5,
			    next_attempt_at = $6,
			    lease_owner = '',
			    lease_expires_at = NULL,
			    updated_at = now()
			WHERE id = $1
		`, sub.ID, status, code, provider.RedactSensitive(msg), maxAtt, nextTry); err != nil {
			return err
		}
		d, err := q.LockDisputeByID(ctx, sub.DisputeID)
		if err == nil {
			_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.submission."+strings.ToLower(status), d.Status, d.Status, "system", "submission_worker", "", provider.RedactSensitive(msg), map[string]any{"code": code, "retryable": retryable}, "")
		}
		metricSubmissionTotal.WithLabelValues(sub.ProviderCode, strings.ToLower(status)).Inc()
		return nil
	})
}
