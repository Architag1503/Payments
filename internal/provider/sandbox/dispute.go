package sandbox

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fiston-user/payments/internal/provider"
	"github.com/google/uuid"
)

// ScriptedDisputeOutcome allows tests to script deterministic failures, timeouts, rate limits,
// or accepted responses for sandbox SubmitDisputeEvidence / WithdrawDispute calls.
type ScriptedDisputeOutcome struct {
	Scenario      string
	Error         error
	Status        string
	FailureCode   string
	FailureReason string
	Retryable     bool
}

type sandboxDisputeRecord struct {
	details       provider.DisputeDetails
	submissionRef string
	files         map[string]string
}

type sandboxDisputeStore struct {
	mu               sync.Mutex
	disputes         map[string]*sandboxDisputeRecord
	submissionByIdem map[string]provider.SubmitEvidenceResult
	withdrawByIdem   map[string]provider.WithdrawDisputeResult
	queue            []ScriptedDisputeOutcome
	submitCalls      int
}

func (p *Provider) ensureDisputeStore() *sandboxDisputeStore {
	p.disputeInitOnce.Do(func() {
		p.disputeStore = &sandboxDisputeStore{
			disputes:         make(map[string]*sandboxDisputeRecord),
			submissionByIdem: make(map[string]provider.SubmitEvidenceResult),
			withdrawByIdem:   make(map[string]provider.WithdrawDisputeResult),
		}
	})
	return p.disputeStore
}

// DisputeSubmitCalls returns total non-idempotent SubmitDisputeEvidence attempts seen by sandbox.
func (p *Provider) DisputeSubmitCalls() int {
	ds := p.ensureDisputeStore()
	ds.mu.Lock()
	defer ds.mu.Unlock()
	return ds.submitCalls
}

// SeedDispute inserts or updates deterministic sandbox dispute state for tests & demos.
func (p *Provider) SeedDispute(d provider.DisputeDetails) {
	ds := p.ensureDisputeStore()
	ds.mu.Lock()
	defer ds.mu.Unlock()
	cp := d
	cp.Provider = p.name
	cp.Simulated = true
	if cp.Category == "" {
		cp.Category = "card_chargeback"
	}
	if cp.Status == "" {
		cp.Status = provider.DisputeStatusEvidenceRequired
	}
	now := time.Now().UTC()
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now
	}
	rec, ok := ds.disputes[cp.ProviderDisputeRef]
	if !ok {
		rec = &sandboxDisputeRecord{files: make(map[string]string)}
		ds.disputes[cp.ProviderDisputeRef] = rec
	}
	rec.details = cp
}

// EnqueueDisputeOutcomes schedules deterministic scripted responses for subsequent evidence submissions.
func (p *Provider) EnqueueDisputeOutcomes(outcomes ...ScriptedDisputeOutcome) {
	ds := p.ensureDisputeStore()
	ds.mu.Lock()
	defer ds.mu.Unlock()
	ds.queue = append(ds.queue, outcomes...)
}

// GetDispute retrieves current sandbox dispute details when dispute retrieval is supported.
func (p *Provider) GetDispute(_ context.Context, providerDisputeRef string) (provider.DisputeDetails, error) {
	if !p.caps.SupportsDisputeRetrieval && !p.caps.SupportsDisputeStatusLookup {
		return provider.DisputeDetails{}, provider.ErrDisputeRetrievalNotSupported
	}
	ref := strings.TrimSpace(providerDisputeRef)
	if ref == "" {
		return provider.DisputeDetails{}, provider.ErrDisputeNotFound
	}
	ds := p.ensureDisputeStore()
	ds.mu.Lock()
	defer ds.mu.Unlock()
	rec, ok := ds.disputes[ref]
	if !ok {
		return provider.DisputeDetails{}, provider.ErrDisputeNotFound
	}
	cp := rec.details
	cp.Provider = p.name
	cp.Simulated = true
	if !p.caps.SupportsDisputeFeeInfo {
		cp.FeeAmount = 0
		cp.FeeCurrency = ""
	}
	return cp, nil
}

// UploadEvidenceFile uploads an evidence file reference into sandbox memory.
func (p *Provider) UploadEvidenceFile(_ context.Context, req provider.EvidenceUploadRequest) (provider.EvidenceUploadResult, error) {
	if !p.caps.SupportsEvidenceFileUploads {
		return provider.EvidenceUploadResult{}, provider.ErrEvidenceUploadNotSupported
	}
	ds := p.ensureDisputeStore()
	ds.mu.Lock()
	defer ds.mu.Unlock()
	fileRef := "sbf_" + p.name + "_" + req.VersionID.String()[:12]
	if rec, ok := ds.disputes[req.ProviderDisputeRef]; ok {
		rec.files[req.VersionID.String()] = fileRef
	}
	return provider.EvidenceUploadResult{
		Provider:        p.name,
		ProviderFileRef: fileRef,
		Simulated:       true,
		Metadata: map[string]any{
			"simulated": true,
			"sha256":    req.SHA256,
			"size":      len(req.Content),
		},
	}, nil
}

// SubmitDisputeEvidence submits an evidence package through the sandbox dispute adapter.
func (p *Provider) SubmitDisputeEvidence(ctx context.Context, req provider.SubmitEvidenceRequest) (provider.SubmitEvidenceResult, error) {
	if !p.caps.SupportsEvidenceSubmission {
		return provider.SubmitEvidenceResult{}, provider.ErrEvidenceSubmissionNotSupported
	}
	return p.handleEvidenceSubmission(ctx, req, false)
}

// UpdateDisputeEvidence updates a previously submitted evidence package when the provider supports updates.
func (p *Provider) UpdateDisputeEvidence(ctx context.Context, req provider.SubmitEvidenceRequest) (provider.SubmitEvidenceResult, error) {
	if !p.caps.SupportsEvidenceSubmissionUpdates {
		return provider.SubmitEvidenceResult{}, provider.ErrEvidenceUpdateNotSupported
	}
	return p.handleEvidenceSubmission(ctx, req, true)
}

func (p *Provider) handleEvidenceSubmission(ctx context.Context, req provider.SubmitEvidenceRequest, isUpdate bool) (provider.SubmitEvidenceResult, error) {
	ds := p.ensureDisputeStore()
	ds.mu.Lock()

	// Pop scripted outcome first so timeout/failure injection triggers deterministically before returning cached submission.
	var scripted *ScriptedDisputeOutcome
	if len(ds.queue) > 0 {
		next := ds.queue[0]
		ds.queue = ds.queue[1:]
		scripted = &next
	}
	idem := strings.TrimSpace(req.IdempotencyKey)
	if idem != "" && scripted == nil {
		if prev, ok := ds.submissionByIdem[idem]; ok {
			ds.mu.Unlock()
			return prev, nil
		}
	}
	ds.submitCalls++

	rec := ds.disputes[req.ProviderDisputeRef]
	if rec != nil && !isUpdate && rec.submissionRef != "" && !p.caps.SupportsEvidenceSubmissionUpdates {
		ds.mu.Unlock()
		return provider.SubmitEvidenceResult{}, provider.ErrEvidencePackageLocked
	}
	if rec != nil && rec.details.DeadlineAt != nil && time.Now().UTC().After(*rec.details.DeadlineAt) && !p.caps.AllowsLateEvidenceSubmission {
		ds.mu.Unlock()
		return provider.SubmitEvidenceResult{}, provider.ErrDisputeDeadlineExpired
	}
	ds.mu.Unlock()

	scen := normalizeScenario(req.Scenario)
	if scripted != nil {
		if scripted.Error != nil {
			// Record acceptance in provider map if simulating timeout-after-accept so lookup detects it!
			if scripted.Scenario == ScenarioAmbiguousTimeout && rec != nil {
				p.recordSandboxSubmission(ds, req, idem)
			}
			return provider.SubmitEvidenceResult{}, scripted.Error
		}
		if scripted.Scenario != "" {
			scen = normalizeScenario(scripted.Scenario)
		}
	}

	switch scen {
	case ScenarioAmbiguousTimeout:
		// Simulate provider accepting the package right before client connection drops.
		p.recordSandboxSubmission(ds, req, idem)
		return provider.SubmitEvidenceResult{}, &provider.ProviderError{
			Code:      "ambiguous_timeout",
			Message:   "sandbox response timed out after evidence submission",
			Class:     provider.FailureTimeout,
			Outcome:   provider.OutcomeUnknownTimeout,
			Retryable: false,
			Cause:     provider.ErrAmbiguousOutcome,
		}
	case ScenarioTimeout:
		return provider.SubmitEvidenceResult{}, &provider.ProviderError{
			Code:      "timeout",
			Message:   "sandbox dispute API timed out",
			Class:     provider.FailureTimeout,
			Outcome:   provider.OutcomePreSendFailure,
			Retryable: true,
			Cause:     provider.ErrProviderTimeout,
		}
	case ScenarioUnavailable:
		return provider.SubmitEvidenceResult{}, &provider.ProviderError{
			Code:      "unavailable",
			Message:   "sandbox dispute API temporarily unavailable",
			Class:     provider.FailureUnavailable,
			Outcome:   provider.OutcomePreSendFailure,
			Retryable: true,
			Cause:     provider.ErrProviderUnavailable,
		}
	case ScenarioRateLimited:
		return provider.SubmitEvidenceResult{}, &provider.ProviderError{
			Code:       "rate_limited",
			Message:    "sandbox dispute API rate limited",
			Class:      provider.FailureRateLimited,
			Outcome:    provider.OutcomePreSendFailure,
			Retryable:  true,
			RetryAfter: 100 * time.Millisecond,
			Cause:      provider.ErrProviderRateLimited,
		}
	case ScenarioFail:
		return provider.SubmitEvidenceResult{
			Provider:      p.name,
			Status:        "rejected",
			SubmittedAt:   time.Now().UTC(),
			FailureCode:   "evidence_rejected",
			FailureReason: "sandbox rejected submitted evidence package",
			Retryable:     false,
			Simulated:     true,
			Metadata:      map[string]any{"simulated": true},
		}, nil
	}
	_ = ctx
	return p.recordSandboxSubmission(ds, req, idem), nil
}

func (p *Provider) recordSandboxSubmission(ds *sandboxDisputeStore, req provider.SubmitEvidenceRequest, idem string) provider.SubmitEvidenceResult {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if idem != "" {
		if prev, ok := ds.submissionByIdem[idem]; ok {
			return prev
		}
	}
	now := time.Now().UTC()
	subRef := "sbsub_" + p.name + "_" + req.PackageID.String()[:12]
	if rec, ok := ds.disputes[req.ProviderDisputeRef]; ok {
		rec.submissionRef = subRef
		rec.details.Status = provider.DisputeStatusEvidenceSubmitted
		rec.details.UpdatedAt = now
	}
	res := provider.SubmitEvidenceResult{
		Provider:              p.name,
		ProviderSubmissionRef: subRef,
		Status:                "accepted",
		SubmittedAt:           now,
		Simulated:             true,
		Metadata: map[string]any{
			"simulated":       true,
			"package_version": req.PackageVersion,
			"manifest_digest": req.ManifestDigest,
			"file_count":      len(req.Files),
		},
	}
	if idem != "" {
		ds.submissionByIdem[idem] = res
	}
	return res
}

// WithdrawDispute concedes/withdraws a dispute at the provider when supported.
func (p *Provider) WithdrawDispute(_ context.Context, req provider.WithdrawDisputeRequest) (provider.WithdrawDisputeResult, error) {
	if !p.caps.SupportsDisputeWithdrawal {
		return provider.WithdrawDisputeResult{}, provider.ErrDisputeWithdrawalNotSupported
	}
	ds := p.ensureDisputeStore()
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if req.IdempotencyKey != "" {
		if prev, ok := ds.withdrawByIdem[req.IdempotencyKey]; ok {
			return prev, nil
		}
	}
	rec, ok := ds.disputes[req.ProviderDisputeRef]
	if ok {
		rec.details.Status = provider.DisputeStatusWithdrawn
		rec.details.UpdatedAt = time.Now().UTC()
	}
	res := provider.WithdrawDisputeResult{
		Provider:    p.name,
		ProviderRef: "sbwd_" + p.name + "_" + uuid.NewString()[:10],
		Status:      provider.DisputeStatusWithdrawn,
		Simulated:   true,
		Metadata:    map[string]any{"simulated": true, "reason": req.Reason},
	}
	if req.IdempotencyKey != "" {
		ds.withdrawByIdem[req.IdempotencyKey] = res
	}
	return res, nil
}

// ListDisputeReconciliations returns authoritative simulated dispute records modified in [from, to].
func (p *Provider) ListDisputeReconciliations(_ context.Context, from, to time.Time) ([]provider.DisputeReconciliationItem, error) {
	if !p.caps.SupportsDisputeReconciliation {
		return nil, provider.ErrDisputeReconciliationNotSupported
	}
	ds := p.ensureDisputeStore()
	ds.mu.Lock()
	defer ds.mu.Unlock()
	var out []provider.DisputeReconciliationItem
	for _, rec := range ds.disputes {
		ts := rec.details.UpdatedAt
		if (!from.IsZero() && ts.Before(from)) || (!to.IsZero() && ts.After(to)) {
			continue
		}
		out = append(out, provider.DisputeReconciliationItem{
			Provider:           p.name,
			ProviderDisputeRef: rec.details.ProviderDisputeRef,
			ProviderPaymentRef: rec.details.ProviderPaymentRef,
			Status:             rec.details.Status,
			ReasonCode:         rec.details.ProviderReasonCode,
			Amount:             rec.details.Amount,
			Currency:           rec.details.Currency,
			FeeAmount:          rec.details.FeeAmount,
			FeeCurrency:        rec.details.FeeCurrency,
			WithheldAmount:     rec.details.WithheldAmount,
			ReturnedAmount:     rec.details.ReturnedAmount,
			SubmissionRef:      rec.submissionRef,
			DeadlineAt:         rec.details.DeadlineAt,
			UpdatedAt:          rec.details.UpdatedAt,
			Simulated:          true,
			Metadata:           rec.details.Metadata,
		})
	}
	slices.SortFunc(out, func(a, b provider.DisputeReconciliationItem) int {
		return strings.Compare(a.ProviderDisputeRef, b.ProviderDisputeRef)
	})
	return out, nil
}

func parseDisputeWebhookFields(rawEventType string, meta map[string]any) (objType, status string, ok bool) {
	ev := strings.ToLower(strings.TrimSpace(rawEventType))
	switch ev {
	case "dispute.created", "dispute.opened", "chargeback.created", "chargeback.opened":
		return "dispute", provider.DisputeStatusOpened, true
	case "dispute.evidence_required", "chargeback.evidence_required":
		return "dispute", provider.DisputeStatusEvidenceRequired, true
	case "dispute.evidence_submitted", "chargeback.evidence_submitted":
		return "dispute", provider.DisputeStatusEvidenceSubmitted, true
	case "dispute.under_review", "chargeback.under_review", "dispute.provider_review":
		return "dispute", provider.DisputeStatusUnderReview, true
	case "dispute.needs_info", "chargeback.needs_info", "dispute.additional_info_required":
		return "dispute", provider.DisputeStatusNeedsInfo, true
	case "dispute.won", "chargeback.won":
		return "dispute", provider.DisputeStatusWon, true
	case "dispute.lost", "chargeback.lost":
		return "dispute", provider.DisputeStatusLost, true
	case "dispute.partially_won", "chargeback.partially_won":
		return "dispute", provider.DisputeStatusPartiallyWon, true
	case "dispute.withdrawn", "chargeback.withdrawn":
		return "dispute", provider.DisputeStatusWithdrawn, true
	case "dispute.closed", "chargeback.closed", "dispute.funds_returned", "dispute.funds_withheld", "dispute.fee_charged", "dispute.deadline_updated":
		return "dispute", provider.DisputeStatusClosed, true
	default:
		_ = meta
		return "", "", false
	}
}

var _ = fmt.Sprintf
