package storage_test

import (
	"strings"
	"testing"

	"github.com/fiston-user/payments/internal/platform/storage"
)

func TestValidateAssetAndKeyGeneration(t *testing.T) {
	t.Parallel()

	pdfBytes := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00}
	htmlBytes := []byte("<html><body><script>alert(1)</script></body></html>")

	t.Run("valid pdf receipt", func(t *testing.T) {
		t.Parallel()
		ct, name, ext, err := storage.ValidateAsset(
			storage.CategoryReceipts, "pay_12345", "receipt.PDF", "application/pdf",
			int64(len(pdfBytes)), pdfBytes, storage.DefaultMaxBytes,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ct != "application/pdf" || name != "receipt.PDF" || ext != ".pdf" {
			t.Fatalf("got (%q, %q, %q), want (application/pdf, receipt.PDF, .pdf)", ct, name, ext)
		}
		k1, err := storage.BuildObjectKey(storage.CategoryReceipts, "pay_12345", ext)
		if err != nil {
			t.Fatalf("BuildObjectKey: %v", err)
		}
		k2, err := storage.BuildObjectKey(storage.CategoryReceipts, "pay_12345", ext)
		if err != nil {
			t.Fatalf("BuildObjectKey 2: %v", err)
		}
		if k1 == k2 {
			t.Fatalf("expected unique keys, got identical %q", k1)
		}
		if !strings.HasPrefix(k1, "receipts/pay_12345/") || !strings.HasSuffix(k1, ".pdf") {
			t.Fatalf("unexpected key format: %q", k1)
		}
	})

	t.Run("valid png invoice", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := storage.ValidateAsset(
			storage.CategoryInvoices, "inv-99", "scan.png", "image/png",
			int64(len(pngBytes)), pngBytes, storage.DefaultMaxBytes,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	tests := []struct {
		name     string
		cat      string
		resID    string
		filename string
		ct       string
		size     int64
		sniff    []byte
	}{
		{"invalid category", "secrets", "id1", "doc.pdf", "application/pdf", 10, pdfBytes},
		{"path traversal resource id", storage.CategoryDisputes, "../etc", "doc.pdf", "application/pdf", 10, pdfBytes},
		{"slash in resource id", storage.CategoryDisputes, "a/b", "doc.pdf", "application/pdf", 10, pdfBytes},
		{"path traversal filename", storage.CategoryDisputes, "disp-1", "../../secret.pdf", "application/pdf", 10, pdfBytes},
		{"backslash filename", storage.CategoryDisputes, "disp-1", `a\b.pdf`, "application/pdf", 10, pdfBytes},
		{"nul byte filename", storage.CategoryDisputes, "disp-1", "a\x00.pdf", "application/pdf", 10, pdfBytes},
		{"unsupported mime", storage.CategoryAttachments, "att-1", "run.exe", "application/x-msdownload", 10, nil},
		{"extension mismatch", storage.CategoryAttachments, "att-1", "evil.html", "application/pdf", 10, pdfBytes},
		{"html masquerading as txt", storage.CategoryAttachments, "att-1", "note.txt", "text/plain", int64(len(htmlBytes)), htmlBytes},
		{"html masquerading as pdf", storage.CategoryDisputes, "disp-1", "fake.pdf", "application/pdf", int64(len(htmlBytes)), htmlBytes},
		{"zero size", storage.CategoryMerchantDocuments, "merch-1", "doc.pdf", "application/pdf", 0, nil},
		{"exceeds max size", storage.CategoryMerchantDocuments, "merch-1", "doc.pdf", "application/pdf", storage.DefaultMaxBytes + 1, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, _, _, err := storage.ValidateAsset(
				tt.cat, tt.resID, tt.filename, tt.ct, tt.size, tt.sniff, storage.DefaultMaxBytes,
			); err == nil {
				t.Fatalf("expected validation error, got nil")
			}
		})
	}
}

func TestValidateObjectKey(t *testing.T) {
	t.Parallel()

	valid := []string{
		"disputes/d1/file.pdf",
		"invoices/inv-2/item.png",
		"receipts/pay_3/r.json",
		"merchant-documents/m4/doc.csv",
		"attachments/res-5/note.txt",
	}
	for _, k := range valid {
		if err := storage.ValidateObjectKey(k); err != nil {
			t.Errorf("ValidateObjectKey(%q) unexpected error: %v", k, err)
		}
	}

	invalid := []string{
		"",
		"/disputes/d1/file.pdf",
		"disputes/../d1/file.pdf",
		`disputes\d1\file.pdf`,
		"unknown/d1/file.pdf",
		"disputes/d1",
		"disputes/d1/a/b.pdf",
		"disputes/d1/.hidden",
	}
	for _, k := range invalid {
		if err := storage.ValidateObjectKey(k); err == nil {
			t.Errorf("ValidateObjectKey(%q) expected error, got nil", k)
		}
	}
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	if err := (storage.Config{}).Validate(); err != nil {
		t.Fatalf("empty config should be valid (disabled): %v", err)
	}
	if err := (storage.Config{Endpoint: "https://example.neon.tech"}).Validate(); err == nil {
		t.Fatal("partial config should fail validation")
	}
	if err := (storage.Config{
		Endpoint:        "ftp://bad.example.com",
		Region:          "us-east-2",
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
	}).Validate(); err == nil {
		t.Fatal("non-http endpoint should fail validation")
	}
}
