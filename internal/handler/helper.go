package handler

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bellala2/TiketEvent/internal/middleware"
	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/response"
	"github.com/bellala2/TiketEvent/internal/service"

)

// Body dibatasi 1 MB supaya tidak bisa dipakai untuk membanjiri memori server.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		return service.NewValidationError("Body request tidak valid",
			model.FieldError{Field: "body", Message: "harus berupa JSON yang valid"})
	}
	return nil
}

// parsePagination membaca ?page=&limit= (default 1 dan 10, limit maksimal 100).
func parsePagination(r *http.Request) (page, limit int, err error) {
	page, limit = 1, 10
	q := r.URL.Query()
	var details []model.FieldError

	if v := q.Get("page"); v != "" {
		n, convErr := strconv.Atoi(v)
		if convErr != nil || n < 1 {
			details = append(details, model.FieldError{Field: "page", Message: "harus bilangan bulat minimal 1"})
		} else {
			page = n
		}
	}
	if v := q.Get("limit"); v != "" {
		n, convErr := strconv.Atoi(v)
		if convErr != nil || n < 1 || n > 100 {
			details = append(details, model.FieldError{Field: "limit", Message: "harus bilangan bulat 1-100"})
		} else {
			limit = n
		}
	}

	if len(details) > 0 {
		return 0, 0, service.NewValidationError("Parameter query tidak valid", details...)
	}
	return page, limit, nil
}

// pathID mengambil {id} dari URL dan memastikan formatnya UUID.
// Kalau tidak valid, langsung menulis 400 dan mengembalikan ok=false.
func pathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.WriteError(w, service.NewValidationError("ID tidak valid",
			model.FieldError{Field: "id", Message: "harus berupa UUID"}))
		return "", false
	}
	return id.String(), true
}

// requireUser mengambil identitas dari context. Kalau tidak ada, menulis 401.
func requireUser(w http.ResponseWriter, r *http.Request) (middleware.AuthUser, bool) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok {
		response.WriteError(w, service.NewError(service.CodeUnauthorized, "Token tidak valid atau sudah kedaluwarsa"))
		return middleware.AuthUser{}, false
	}
	return user, true
}

// currentRole mengembalikan role pemanggil, atau "" kalau pemanggil adalah publik.
func currentRole(r *http.Request) string {
	if user, ok := middleware.UserFromContext(r.Context()); ok {
		return user.Role
	}
	return ""
}

