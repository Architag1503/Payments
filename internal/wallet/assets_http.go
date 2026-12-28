package wallet

import (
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
	maxRequest := h.svc.maxBytes() + (256 << 10) // allow multipart boundary/header overhead
	r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
	mr, err := r.MultipartReader()
	if err != nil {
		return httpx.NewError(http.StatusBadRequest, "bad_request", "request must be multipart/form-data")
	}

	var category, resourceID, filename, declaredType string
	var fileBody io.Reader
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return httpx.NewError(http.StatusBadRequest, "bad_request", "invalid multipart upload")
		}
		switch part.FormName() {
		case "category":
			b, err := io.ReadAll(io.LimitReader(part, 128))
			_ = part.Close()
			if err != nil {
				return err
			}
			category = string(b)
		case "resource_id":
			b, err := io.ReadAll(io.LimitReader(part, 256))
			_ = part.Close()
			if err != nil {
				return err
			}
			resourceID = string(b)
		case "file":
			filename = part.FileName()
			declaredType = part.Header.Get("Content-Type")
			fileBody = part
		default:
			_ = part.Close()
		}
		if fileBody != nil {
			// Stream the file part immediately rather than buffering extra form parts.
			break
		}
	}

	if fileBody == nil {
		var v apperr.ValidationError
		v.Add("file", "multipart file part is required")
		return v.Err()
	}
	defer func() {
		if c, ok := fileBody.(io.Closer); ok {
			_ = c.Close()
		}
	}()

	asset, err := h.svc.Upload(r.Context(), caller(r.Context()), UploadAssetInput{
		Category:    category,
		ResourceID:  resourceID,
		Filename:    filename,
		ContentType: declaredType,
		Body:        fileBody,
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
