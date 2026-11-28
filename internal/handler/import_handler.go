package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"

	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/response"
	"github.com/bellala2/TiketEvent/internal/service"
)

const maxUploadBytes = 5 << 20 // 5 MB

type importService interface {
	Submit(ctx context.Context, userID, fileName string, data []byte) (*model.ImportAccepted, error)
	Get(ctx context.Context, id string) (*model.ImportJob, error)
}

type ImportHandler struct {
	svc importService
}

func NewImportHandler(svc importService) *ImportHandler {
	return &ImportHandler{svc: svc}
}

func fileError(message string) error {
	return service.NewValidationError("Validasi gagal", model.FieldError{Field: "file", Message: message})
}

// Upload menjawab POST /events/import (admin)
func (h *ImportHandler) Upload(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	// Batas body sedikit di atas 5 MB (ada overhead pembungkus multipart).
	limit := int64(maxUploadBytes + (1 << 20))
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseMultipartForm(limit); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			response.WriteError(w, fileError("ukuran maksimal 5 MB"))
		} else {
			response.WriteError(w, fileError("wajib diisi (form-data dengan field file)"))
		}
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		response.WriteError(w, fileError("wajib diisi (form-data dengan field file)"))
		return
	}
	defer func() {
		_ = file.Close()
	}()

	data, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil {
		response.WriteError(w, fileError("file tidak dapat dibaca"))
		return
	}

	accepted, err := h.svc.Submit(r.Context(), user.ID, filepath.Base(header.Filename), data)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusAccepted, "File diterima dan masuk antrean", accepted, nil)
}

// Get menjawab GET /import-jobs/{id} (admin).
func (h *ImportHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	job, err := h.svc.Get(r.Context(), id)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Status job berhasil diambil", job, nil)
}
