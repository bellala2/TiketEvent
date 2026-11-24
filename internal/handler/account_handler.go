package handler

import (
	"context"
	"net/http"

	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/response"
)

type accountService interface {
	UpdateProfile(ctx context.Context, userID string, req model.UpdateProfileRequest) (*model.UserResponse, error)
	ChangePassword(ctx context.Context, userID string, req model.ChangePasswordRequest) error
	Delete(ctx context.Context, userID string) error
}

type AccountHandler struct {
	svc accountService
}

func NewAccountHandler(svc accountService) *AccountHandler {
	return &AccountHandler{svc: svc}
}

// UpdateProfile menjawab PUT /users/me (customer).
func (h *AccountHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	var req model.UpdateProfileRequest
	if err := decodeJSON(w, r, &req); err != nil {
		response.WriteError(w, err)
		return
	}
	updated, err := h.svc.UpdateProfile(r.Context(), user.ID, req)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Profil berhasil diperbarui", updated, nil)
}

// ChangePassword menjawab PATCH /users/me/password (customer).
func (h *AccountHandler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	var req model.ChangePasswordRequest
	if err := decodeJSON(w, r, &req); err != nil {
		response.WriteError(w, err)
		return
	}
	if err := h.svc.ChangePassword(r.Context(), user.ID, req); err != nil {
		response.WriteError(w, err)
		return
	}
	// data harus berupa objek (bukan null), jadi dikirim objek kosong {}.
	response.WriteSuccess(w, http.StatusOK, "Password berhasil diubah", struct{}{}, nil)
}

// Delete menjawab DELETE /users/me (customer).
// Memakai 200 + envelope (bukan 204) karena brief mewajibkan SEMUA response berenvelope.
func (h *AccountHandler) Delete(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	if err := h.svc.Delete(r.Context(), user.ID); err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Akun berhasil dihapus", map[string]string{"id": user.ID}, nil)
}
