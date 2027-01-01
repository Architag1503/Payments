package approval

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestApprovalStateMachineTransitions(t *testing.T) {
	t.Parallel()
	valid := [][2]ApprovalState{
		{StateDraft, StatePendingApproval},
		{StatePendingApproval, StateInReview},
		{StatePendingApproval, StateApproved},
		{StatePendingApproval, StateRejected},
		{StatePendingApproval, StateExpired},
		{StatePendingApproval, StateCancelled},
		{StateInReview, StateApproved},
		{StateApproved, StateExecutionQueued},
		{StateExecutionQueued, StateExecuting},
		{StateExecuting, StateExecutionSucceeded},
		{StateExecuting, StateExecutionFailed},
		{StateExecuting, StateExecutionRequiresReview},
		{StateExecutionRequiresReview, StateExecutionQueued},
	}
	for _, pair := range valid {
		if !pair[0].CanBecome(pair[1]) {
			t.Errorf("expected transition %s -> %s to be allowed", pair[0], pair[1])
		}
	}

	invalid := [][2]ApprovalState{
		{StateRejected, StateApproved},
		{StateRejected, StateExecutionQueued},
		{StateExpired, StateApproved},
		{StateExpired, StateExecutionQueued},
		{StateCancelled, StateApproved},
		{StateCancelled, StateExecutionSucceeded},
		{StateExecutionSucceeded, StateCancelled},
		{StateExecutionSucceeded, StateExecutionFailed},
		{StateExecutionFailed, StateExecutionSucceeded},
	}
	for _, pair := range invalid {
		if pair[0].CanBecome(pair[1]) {
			t.Errorf("expected transition %s -> %s to be disallowed", pair[0], pair[1])
		}
	}
}

func TestCanonicalDigestDeterministicAndTamperProof(t *testing.T) {
	t.Parallel()
	key := []byte("unit-test-hmac-secret-key")
	mID := uuid.New()
	uID := uuid.New()
	tID := uuid.New()
	pID := uuid.New()

	p1 := SnapshotPayload{
		MerchantID:      mID,
		InitiatedBy:     uID,
		OperationType:   "escrow.release",
		TargetType:      "escrow",
		TargetID:        tID,
		AmountMinor:     1000000,
		Currency:        "INR",
		PolicyID:        pID,
		PolicyVersion:   1,
		CanonicalParams: json.RawMessage(`{"b":2,"a":1,"idempotency_key":"k1","correlation_id":"c1"}`),
	}
	p2 := SnapshotPayload{
		MerchantID:      mID,
		InitiatedBy:     uID,
		OperationType:   "ESCROW.RELEASE",
		TargetType:      "ESCROW",
		TargetID:        tID,
		AmountMinor:     1000000,
		Currency:        "inr",
		PolicyID:        pID,
		PolicyVersion:   1,
		CanonicalParams: json.RawMessage(`{"a":1,"b":2,"idempotency_key":"k2"}`),
	}

	_, _, dig1, mac1, err := BuildCanonicalDigest(p1, key)
	if err != nil {
		t.Fatalf("BuildCanonicalDigest p1: %v", err)
	}
	_, _, dig2, mac2, err := BuildCanonicalDigest(p2, key)
	if err != nil {
		t.Fatalf("BuildCanonicalDigest p2: %v", err)
	}
	if dig1 != dig2 || mac1 != mac2 {
		t.Fatalf("canonical normalization failed: dig1=%s dig2=%s", dig1, dig2)
	}

	// Mutating amount invalidates integrity verification.
	tampered := p1
	tampered.AmountMinor = 2000000
	if err := VerifySnapshotIntegrity(tampered, dig1, mac1, key); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch for tampered amount, got %v", err)
	}

	// Raw card PANs or sensitive keys must be rejected cleanly.
	rawCard := p1
	rawCard.CanonicalParams = json.RawMessage(`{"card_number":"4111222233334444"}`)
	if _, _, _, _, err := BuildCanonicalDigest(rawCard, key); !errors.Is(err, ErrCredentialsRejected) {
		t.Fatalf("expected ErrCredentialsRejected, got %v", err)
	}
}

func TestPolicyValidationAndLeastPrivilegeRoles(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	negMax := int64(500)

	// Max < Min rejected
	if _, err := validatePolicySpec(now, "escrow.release", "INR", 1000, &negMax, nil, 10, "sequential", nil, nil, nil, false, false, false, 3600, 0, 0, "", now, nil, []PolicyStageSpec{
		{StageOrder: 1, Name: "S1", AllowedRoles: []string{RoleFinanceChecker}, MinApprovals: 1},
	}); err == nil {
		t.Fatal("expected error when max_amount_minor < min_amount_minor")
	}

	// Maker/owner/admin roles must NOT carry approval.request.approve by default
	for _, r := range []string{RoleMerchantOwner, RoleFinanceMaker, RolePlatformAdmin, RoleReadOnlyAuditor} {
		if slices.Contains(DefaultRolePermissions[r], PermRequestApprove) {
			t.Errorf("role %s must exclude %s for separation of duties", r, PermRequestApprove)
		}
	}
}
