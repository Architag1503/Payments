package wallet_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/storage"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/google/uuid"
)

type memoryStorage struct {
	mu      sync.Mutex
	objects map[string]memObj
}

type memObj struct {
	data        []byte
	contentType string
}

func newMemoryStorage() *memoryStorage {
	return &memoryStorage{objects: make(map[string]memObj)}
}

func (m *memoryStorage) Bucket() string            { return storage.DefaultBucket }
func (m *memoryStorage) MaxSizeBytes() int64       { return storage.DefaultMaxBytes }
func (m *memoryStorage) PresignTTL() time.Duration { return 5 * time.Minute }

func (m *memoryStorage) Put(_ context.Context, key, contentType string, body io.Reader, _ int64, _ map[string]string) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = memObj{data: b, contentType: contentType}
	return nil
}

func (m *memoryStorage) Get(_ context.Context, key string) (*storage.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[key]
	if !ok {
		return nil, storage.ErrObjectNotFound
	}
	return &storage.Object{
		Body:          io.NopCloser(bytes.NewReader(o.data)),
		ContentType:   o.contentType,
		ContentLength: int64(len(o.data)),
	}, nil
}

func (m *memoryStorage) Head(_ context.Context, key string) (storage.ObjectInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[key]
	if !ok {
		return storage.ObjectInfo{}, storage.ErrObjectNotFound
	}
	return storage.ObjectInfo{ContentType: o.contentType, ContentLength: int64(len(o.data))}, nil
}

func (m *memoryStorage) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}

func (m *memoryStorage) PresignGet(_ context.Context, key, _ string, ttl time.Duration) (storage.PresignedURL, error) {
	return storage.PresignedURL{
		URL:       "https://storage.example.invalid/payment-assets/" + key + "?X-Amz-Signature=test",
		Method:    http.MethodGet,
		ExpiresAt: time.Now().UTC().Add(ttl),
	}, nil
}

func (m *memoryStorage) PresignPut(_ context.Context, key, _ string, _ int64, ttl time.Duration) (storage.PresignedURL, error) {
	return storage.PresignedURL{
		URL:       "https://storage.example.invalid/payment-assets/" + key + "?X-Amz-Signature=test",
		Method:    http.MethodPut,
		ExpiresAt: time.Now().UTC().Add(ttl),
	}, nil
}

func newAssetTestAPI(t *testing.T, st storage.Store) (http.Handler, *auth.Signer) {
	t.Helper()
	pool := newPool(t)
	svc := wallet.NewService(wallet.NewStore(pool))
	mux := http.NewServeMux()
	wallet.NewHandler(svc, idempotency.NewStore(pool, nil)).Register(mux)
	wallet.NewAssetHandler(wallet.NewAssetService(pool, st)).Register(mux)
	pub, key, _ := ed25519.GenerateKey(nil)
	return authn.NewVerifier(pub).Require(mux), auth.NewSigner(key, time.Minute)
}

func multipartUploadReq(t *testing.T, token, category, resourceID, filename, contentType string, data []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("category", category)
	_ = mw.WriteField("resource_id", resourceID)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
	h.Set("Content-Type", contentType)
	fw, err := mw.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/assets", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

func TestAssetUploadDownloadAuthorizationAndDelete(t *testing.T) {
	t.Parallel()
	mem := newMemoryStorage()
	api, signer := newAssetTestAPI(t, mem)

	aliceToken, err := signer.Issue(uuid.New(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	bobToken, err := signer.Issue(uuid.New(), time.Now())
	if err != nil {
		t.Fatal(err)
	}

	pdfPayload := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")

	// Unauthenticated upload must be rejected.
	rr := httptest.NewRecorder()
	api.ServeHTTP(rr, multipartUploadReq(t, "", storage.CategoryReceipts, "pay_100", "receipt.pdf", "application/pdf", pdfPayload))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated upload status = %d, want 401", rr.Code)
	}

	// Authorized upload by Alice succeeds.
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, multipartUploadReq(t, aliceToken, storage.CategoryReceipts, "pay_100", "receipt.pdf", "application/pdf", pdfPayload))
	if rr.Code != http.StatusCreated {
		t.Fatalf("authorized upload status = %d, want 201: %s", rr.Code, rr.Body.String())
	}
	var created wallet.Asset
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created asset: %v", err)
	}
	if created.Status != "ready" || created.Bucket != storage.DefaultBucket || !strings.HasPrefix(created.ObjectKey, "receipts/pay_100/") {
		t.Fatalf("unexpected created asset: %+v", created)
	}

	// Another user (Bob) cannot view metadata, presign, download, or delete Alice's asset.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/assets/" + created.ID.String()},
		{http.MethodGet, "/v1/assets/" + created.ID.String() + "/url"},
		{http.MethodGet, "/v1/assets/" + created.ID.String() + "/download"},
		{http.MethodDelete, "/v1/assets/" + created.ID.String()},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+bobToken)
		resp := httptest.NewRecorder()
		api.ServeHTTP(resp, req)
		if resp.Code != http.StatusNotFound {
			t.Errorf("bob %s %s status = %d, want 404", tc.method, tc.path, resp.Code)
		}
	}

	// Alice can download through the authorized endpoint.
	dlReq := httptest.NewRequest(http.MethodGet, "/v1/assets/"+created.ID.String()+"/download", nil)
	dlReq.Header.Set("Authorization", "Bearer "+aliceToken)
	dlResp := httptest.NewRecorder()
	api.ServeHTTP(dlResp, dlReq)
	if dlResp.Code != http.StatusOK || !bytes.Equal(dlResp.Body.Bytes(), pdfPayload) {
		t.Fatalf("alice download status = %d, body match = %v", dlResp.Code, bytes.Equal(dlResp.Body.Bytes(), pdfPayload))
	}

	// Alice can request a short-lived signed URL.
	urlReq := httptest.NewRequest(http.MethodGet, "/v1/assets/"+created.ID.String()+"/url", nil)
	urlReq.Header.Set("Authorization", "Bearer "+aliceToken)
	urlResp := httptest.NewRecorder()
	api.ServeHTTP(urlResp, urlReq)
	if urlResp.Code != http.StatusOK {
		t.Fatalf("alice url status = %d, want 200: %s", urlResp.Code, urlResp.Body.String())
	}

	// Alice deletes the asset; afterward both DB lookup and storage object are gone.
	delReq := httptest.NewRequest(http.MethodDelete, "/v1/assets/"+created.ID.String(), nil)
	delReq.Header.Set("Authorization", "Bearer "+aliceToken)
	delResp := httptest.NewRecorder()
	api.ServeHTTP(delResp, delReq)
	if delResp.Code != http.StatusNoContent {
		t.Fatalf("alice delete status = %d, want 204", delResp.Code)
	}
	if _, err := mem.Head(t.Context(), created.ObjectKey); !errors.Is(err, storage.ErrObjectNotFound) {
		t.Fatalf("expected object deleted from storage, got err=%v", err)
	}

	// Deleted asset is no longer accessible.
	afterReq := httptest.NewRequest(http.MethodGet, "/v1/assets/"+created.ID.String()+"/download", nil)
	afterReq.Header.Set("Authorization", "Bearer "+aliceToken)
	afterResp := httptest.NewRecorder()
	api.ServeHTTP(afterResp, afterReq)
	if afterResp.Code != http.StatusNotFound {
		t.Fatalf("download after delete status = %d, want 404", afterResp.Code)
	}
}

func TestAssetUploadMultipartEdgeCases(t *testing.T) {
	t.Parallel()
	mem := newMemoryStorage()
	api, signer := newAssetTestAPI(t, mem)

	aliceToken, err := signer.Issue(uuid.New(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pdfPayload := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")

	// 1. Field order independence: "file" sent BEFORE "category" and "resource_id".
	var reorderedBuf bytes.Buffer
	mw := multipart.NewWriter(&reorderedBuf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="ordered.pdf"`)
	h.Set("Content-Type", "application/pdf")
	fw, err := mw.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(pdfPayload)
	_ = mw.WriteField("category", storage.CategoryReceipts)
	_ = mw.WriteField("resource_id", "pay_reorder_1")
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/assets", &reorderedBuf)
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rr := httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("file-first multipart upload status = %d, want 201: %s", rr.Code, rr.Body.String())
	}

	// 2. Oversized file (> DefaultMaxBytes = 5 MiB) is rejected with 413.
	tooBig := bytes.Repeat([]byte("A"), int(storage.DefaultMaxBytes)+64)
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, multipartUploadReq(t, aliceToken, storage.CategoryReceipts, "pay_big", "big.pdf", "application/pdf", append([]byte("%PDF-1.4\n"), tooBig...)))
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload status = %d, want 413: %s", rr.Code, rr.Body.String())
	}

	// 3. Duplicate file parts rejected with 400.
	var dupBuf bytes.Buffer
	dw := multipart.NewWriter(&dupBuf)
	_ = dw.WriteField("category", storage.CategoryReceipts)
	_ = dw.WriteField("resource_id", "pay_dup")
	for _, fname := range []string{"a.pdf", "b.pdf"} {
		dh := make(textproto.MIMEHeader)
		dh.Set("Content-Disposition", `form-data; name="file"; filename="`+fname+`"`)
		dh.Set("Content-Type", "application/pdf")
		p, _ := dw.CreatePart(dh)
		_, _ = p.Write(pdfPayload)
	}
	_ = dw.Close()
	dupReq := httptest.NewRequest(http.MethodPost, "/v1/assets", &dupBuf)
	dupReq.Header.Set("Authorization", "Bearer "+aliceToken)
	dupReq.Header.Set("Content-Type", dw.FormDataContentType())
	dupResp := httptest.NewRecorder()
	api.ServeHTTP(dupResp, dupReq)
	if dupResp.Code != http.StatusBadRequest {
		t.Fatalf("duplicate file upload status = %d, want 400: %s", dupResp.Code, dupResp.Body.String())
	}

	// 4. Malformed multipart payload rejected cleanly with 400 (never 500).
	badReq := httptest.NewRequest(http.MethodPost, "/v1/assets", strings.NewReader("--broken-boundary\r\ngarbage"))
	badReq.Header.Set("Authorization", "Bearer "+aliceToken)
	badReq.Header.Set("Content-Type", "multipart/form-data; boundary=wrong-boundary")
	badResp := httptest.NewRecorder()
	api.ServeHTTP(badResp, badReq)
	if badResp.Code != http.StatusBadRequest {
		t.Fatalf("malformed multipart status = %d, want 400: %s", badResp.Code, badResp.Body.String())
	}
}
