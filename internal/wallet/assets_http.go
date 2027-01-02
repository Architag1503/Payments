package wallet

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/storage"
	"github.com/google/uuid"
)

// AssetHandler serves authenticated private object storage operations over HTTP.
type AssetHandler struct {
	svc *AssetService
}

// NewAssetHandler returns an AssetHandler backed by svc.
func NewAssetHandler(svc *AssetService) *AssetHandler {
	return &AssetHandler{svc: svc}
}

// Register adds the private asset endpoints to mux (behind authn.Verifier.Require).
func (h *AssetHandler) Register(mux *http.ServeMux) {
	mux.Handle("POST /v1/assets", httpx.HandlerFunc(h.upload))
	mux.Handle("POST /v1/assets/presign", httpx.HandlerFunc(h.presignUpload))
	mux.Handle("POST /v1/assets/{id}/complete", httpx.HandlerFunc(h.completeUpload))
	mux.Handle("GET /v1/assets/{id}", httpx.HandlerFunc(h.get))
	mux.Handle("GET /v1/assets/{id}/url", httpx.HandlerFunc(h.downloadURL))
	mux.Handle("GET /v1/assets/{id}/download", httpx.HandlerFunc(h.download))
	mux.Handle("DELETE /v1/assets/{id}", httpx.HandlerFunc(h.delete))
}

func assetIDParam(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return uuid.Nil, ErrAssetNotFound
	}
	return id, nil
}

func (h *AssetHandler) upload(w http.ResponseWriter, r *http.Request) error {
	maxFileBytes := h.svc.maxBytes()
	maxRequest := maxFileBytes + (256 << 10) // allow multipart boundary/header overhead
	r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
	mr, err := r.MultipartReader()
	if err != nil {
		return httpx.NewError(http.StatusBadRequest, "bad_request", "request must be multipart/form-data")
	}

	const maxMultipartParts = 16
	var category, resourceID, filename, declaredType string
	var fileData []byte
	var hasFile bool
	for parts := 0; ; parts++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return httpx.NewError(http.StatusRequestEntityTooLarge, "request_too_large", "upload exceeds maximum allowed size")
			}
			return httpx.NewError(http.StatusBadRequest, "bad_request", "invalid multipart upload")
		}
		if parts >= maxMultipartParts {
			_ = part.Close()
			return httpx.NewError(http.StatusBadRequest, "bad_request", "too many multipart form parts")
		}
		switch part.FormName() {
		case "category":
			b, err := io.ReadAll(io.LimitReader(part, 128))
			_ = part.Close()
			if err != nil {
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					return httpx.NewError(http.StatusRequestEntityTooLarge, "request_too_large", "upload exceeds maximum allowed size")
				}
				return err
			}
			category = string(b)
		case "resource_id":
			b, err := io.ReadAll(io.LimitReader(part, 256))
			_ = part.Close()
			if err != nil {
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					return httpx.NewError(http.StatusRequestEntityTooLarge, "request_too_large", "upload exceeds maximum allowed size")
				}
				return err
			}
			resourceID = string(b)
		case "file":
			if hasFile {
				_ = part.Close()
				return httpx.NewError(http.StatusBadRequest, "bad_request", "multiple file parts are not supported")
			}
			filename = part.FileName()
			declaredType = part.Header.Get("Content-Type")
			b, err := io.ReadAll(io.LimitReader(part, maxFileBytes+1))
			_ = part.Close()
			if err != nil {
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					return httpx.NewError(http.StatusRequestEntityTooLarge, "request_too_large", "upload exceeds maximum allowed size")
				}
				return httpx.NewError(http.StatusBadRequest, "bad_request", "failed to read uploaded file")
			}
			if int64(len(b)) > maxFileBytes {
				return httpx.NewError(http.StatusRequestEntityTooLarge, "file_too_large", "uploaded file exceeds maximum allowed size")
			}
			fileData = b
			hasFile = true
		default:
			_ = part.Close()
		}
	}

	if !hasFile {
		var v apperr.ValidationError
		v.Add("file", "multipart file part is required")
		return v.Err()
	}

	asset, err := h.svc.Upload(r.Context(), caller(r.Context()), UploadAssetInput{
		Category:    category,
		ResourceID:  resourceID,
		Filename:    filename,
		ContentType: declaredType,
		Body:        bytes.NewReader(fileData),
	})
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/v1/assets/"+asset.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, asset)
	return nil
}

func (h *AssetHandler) presignUpload(w http.ResponseWriter, r *http.Request) error {
	var req PresignUploadInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.CreatePresignedUpload(r.Context(), caller(r.Context()), req)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/v1/assets/"+res.Asset.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, res)
	return nil
}

func (h *AssetHandler) completeUpload(w http.ResponseWriter, r *http.Request) error {
	id, err := assetIDParam(r)
	if err != nil {
		return err
	}
	asset, err := h.svc.CompleteUpload(r.Context(), caller(r.Context()), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, asset)
	return nil
}

func (h *AssetHandler) get(w http.ResponseWriter, r *http.Request) error {
	id, err := assetIDParam(r)
	if err != nil {
		return err
	}
	asset, err := h.svc.Get(r.Context(), caller(r.Context()), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, asset)
	return nil
}

func (h *AssetHandler) downloadURL(w http.ResponseWriter, r *http.Request) error {
	id, err := assetIDParam(r)
	if err != nil {
		return err
	}
	res, err := h.svc.PresignedDownloadURL(r.Context(), caller(r.Context()), id)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *AssetHandler) download(w http.ResponseWriter, r *http.Request) error {
	id, err := assetIDParam(r)
	if err != nil {
		return err
	}
	asset, obj, err := h.svc.Download(r.Context(), caller(r.Context()), id)
	if err != nil {
		return err
	}
	defer obj.Body.Close()

	disp := "attachment"
	if safe, _, err := storage.SanitizeFilename(asset.Filename); err == nil {
		disp = fmt.Sprintf(`attachment; filename="%s"`, safe)
	}
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("Content-Disposition", disp)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, obj.Body); err != nil {
		abort(r, err)
	}
	return nil
}

func (h *AssetHandler) delete(w http.ResponseWriter, r *http.Request) error {
	id, err := assetIDParam(r)
	if err != nil {
		return err
	}
	if err := h.svc.Delete(r.Context(), caller(r.Context()), id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
