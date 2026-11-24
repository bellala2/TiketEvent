package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/repository"
)

type AccountRepository interface {
	GetByID(ctx context.Context, id string) (*model.User, error)
	UpdateProfile(ctx context.Context, id, name, email string) (*model.User, error)
	UpdatePassword(ctx context.Context, id, passwordHash string) error
	Delete(ctx context.Context, id string) error
}

// Token masih valid tapi usernya sudah tidak ada (mis. akun sudah dihapus).
var errAccountGone = NewError(CodeUnauthorized, "Token tidak valid atau sudah kedaluwarsa")

type AccountService struct {
	users AccountRepository
}

func NewAccountService(users AccountRepository) *AccountService {
	return &AccountService{users: users}
}

// UpdateProfile (PUT): mengganti name dan email milik user yang sedang login.
func (s *AccountService) UpdateProfile(ctx context.Context, userID string, req model.UpdateProfileRequest) (*model.UserResponse, error) {
	name := strings.TrimSpace(req.Name)
	email := normalizeEmail(req.Email)

	var details []model.FieldError
	if n := utf8.RuneCountInString(name); n < 3 || n > 100 {
		details = append(details, model.FieldError{Field: "name", Message: "harus 3-100 karakter"})
	}
	if !isValidEmail(email) {
		details = append(details, model.FieldError{Field: "email", Message: "format email tidak valid"})
	}
	if len(details) > 0 {
		return nil, NewValidationError("Validasi gagal", details...)
	}

	user, err := s.users.UpdateProfile(ctx, userID, name, email)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrDuplicateEmail):
			return nil, NewError(CodeConflict, "Email sudah terdaftar")
		case errors.Is(err, repository.ErrNotFound):
			return nil, errAccountGone
		}
		return nil, err
	}
	resp := toUserResponse(user)
	return &resp, nil
}

// passwordProblem mengembalikan pesan kesalahan, atau "" kalau password valid.
func passwordProblem(pw string) string {
	if len(pw) < 8 || len(pw) > 72 { // bcrypt hanya membaca 72 byte
		return "harus 8-72 karakter"
	}
	if !hasLetterAndDigit(pw) {
		return "minimal satu huruf dan satu angka"
	}
	return ""
}

// ChangePassword (PATCH): mengganti password setelah memastikan password lama benar.
func (s *AccountService) ChangePassword(ctx context.Context, userID string, req model.ChangePasswordRequest) error {
	var details []model.FieldError
	if req.CurrentPassword == "" {
		details = append(details, model.FieldError{Field: "current_password", Message: "wajib diisi"})
	}
	if msg := passwordProblem(req.NewPassword); msg != "" {
		details = append(details, model.FieldError{Field: "new_password", Message: msg})
	} else if req.NewPassword == req.CurrentPassword {
		details = append(details, model.FieldError{Field: "new_password", Message: "tidak boleh sama dengan password saat ini"})
	}
	if len(details) > 0 {
		return NewValidationError("Validasi gagal", details...)
	}

	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return errAccountGone
		}
		return err
	}

	// Password lama salah = kesalahan input (400), BUKAN masalah token (401).
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.CurrentPassword)) != nil {
		return NewValidationError("Validasi gagal",
			model.FieldError{Field: "current_password", Message: "password saat ini salah"})
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := s.users.UpdatePassword(ctx, userID, string(hash)); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return errAccountGone
		}
		return err
	}
	return nil
}

// Delete (DELETE): menghapus akun customer milik sendiri.
func (s *AccountService) Delete(ctx context.Context, userID string) error {
	if err := s.users.Delete(ctx, userID); err != nil {
		switch {
		case errors.Is(err, repository.ErrInUse):
			return NewError(CodeConflict, "Akun tidak bisa dihapus karena sudah memiliki riwayat order")
		case errors.Is(err, repository.ErrNotFound):
			return errAccountGone
		}
		return err
	}
	return nil
}
