package approval

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

var (
	reRawPAN       = regexp.MustCompile(`\b\d{12,19}\b`)
	reSensitiveKey = regexp.MustCompile(`(?i)\b(cvv|cvc|card_number|pan|pin|secret_key|private_key|account_number|iban|routing_number|swift_bic|sort_code|ifsc|sk_live|sk_test|rzp_live)(?:[=:\s_\-]|\b)`)
)

// sanitizeParams ensures no raw card PANs, CVVs, banking account numbers, or secrets
// ever enter immutable approval snapshots or audit logs.
func sanitizeParams(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if reRawPAN.Match(raw) || reSensitiveKey.Match(raw) {
		return nil, ErrCredentialsRejected
	}
	// Canonicalize JSON by decoding into any and re-marshaling (encoding/json sorts map keys deterministically).
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("%w: invalid operation_params JSON", ErrInvalidPolicy)
	}
	// Strip volatile non-semantic fields so retries/correlation headers never destabilize digest.
	if m, ok := parsed.(map[string]any); ok {
		delete(m, "idempotency_key")
		delete(m, "correlation_id")
		delete(m, "request_id")
		parsed = m
	}
	canon, err := json.Marshal(parsed)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(canon), nil
}

// SnapshotPayload captures all immutable fields bound to a cryptographic approval digest.
type SnapshotPayload struct {
	MerchantID      uuid.UUID
	InitiatedBy     uuid.UUID
	OperationType   string
	TargetType      string
	TargetID        uuid.UUID
	AmountMinor     int64
	Currency        string
	RecipientRef    string
	RecipientUserID *uuid.UUID
	PolicyID        uuid.UUID
	PolicyVersion   int32
	CanonicalParams json.RawMessage
}

// BuildCanonicalDigest computes deterministic canonical JSON serialization, canonical string representation,
// SHA-256 hex digest, and HMAC-SHA256 integrity tag bound with serverKey.
func BuildCanonicalDigest(p SnapshotPayload, serverKey []byte) (paramsJSON []byte, canonicalPayload, shaHex, hmacHex string, err error) {
	cleanParams, err := sanitizeParams(p.CanonicalParams)
	if err != nil {
		return nil, "", "", "", err
	}
	op := strings.ToLower(strings.TrimSpace(p.OperationType))
	tt := strings.ToLower(strings.TrimSpace(p.TargetType))
	cur := strings.ToUpper(strings.TrimSpace(p.Currency))
	rec := strings.TrimSpace(p.RecipientRef)
	if reRawPAN.MatchString(rec) || reSensitiveKey.MatchString(rec) {
		return nil, "", "", "", ErrCredentialsRejected
	}
	recUID := ""
	if p.RecipientUserID != nil && *p.RecipientUserID != uuid.Nil {
		recUID = p.RecipientUserID.String()
	}

	canonicalPayload = fmt.Sprintf(
		"paynest:approval:v1|merchant=%s|maker=%s|op=%s|target_type=%s|target=%s|amount=%d|currency=%s|recipient=%s|recipient_uid=%s|policy=%s:%d|params=%s",
		p.MerchantID, p.InitiatedBy, op, tt, p.TargetID,
		p.AmountMinor, cur, rec, recUID, p.PolicyID, p.PolicyVersion, string(cleanParams),
	)

	sum := sha256.Sum256([]byte(canonicalPayload))
	shaHex = hex.EncodeToString(sum[:])

	mac := hmac.New(sha256.New, serverKey)
	mac.Write([]byte(canonicalPayload))
	hmacHex = hex.EncodeToString(mac.Sum(nil))

	return cleanParams, canonicalPayload, shaHex, hmacHex, nil
}

// VerifySnapshotIntegrity recomputes canonical string + SHA-256 + HMAC from immutable snapshot fields
// and compares them strictly in constant time against expectedDigest and expectedHMAC.
func VerifySnapshotIntegrity(p SnapshotPayload, expectedDigest, expectedHMAC string, serverKey []byte) error {
	_, _, gotDigest, gotHMAC, err := BuildCanonicalDigest(p, serverKey)
	if err != nil {
		return err
	}
	if !hmac.Equal([]byte(gotDigest), []byte(expectedDigest)) {
		return fmt.Errorf("%w: digest mismatch", ErrDigestMismatch)
	}
	if expectedHMAC != "" && len(serverKey) > 0 && !hmac.Equal([]byte(gotHMAC), []byte(expectedHMAC)) {
		return fmt.Errorf("%w: hmac integrity verification failed", ErrDigestMismatch)
	}
	return nil
}
