package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/repository"
)

type RefreshTokenStore interface {
	Create(ctx context.Context, userID, tokenHash string, expiresAt time.Time) error
	Consume(ctx context.Context, tokenHash string, now time.Time) (string, error)
}

var errInvalidRefresh = NewError(CodeUnauthorized, "Refresh token tidak valid atau sudah kedaluwarsa")

// WithRefreshTokens mengaktifkan refresh token. Tanpa ini, login tidak mengeluarkan refresh token.
func (s *AuthService) WithRefreshTokens(store RefreshTokenStore, ttl time.Duration) *AuthService {
	s.refresh = store
	s.refreshTTL = ttl
	return s
}

func hashRefreshToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

func newRefreshToken() (plain, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("generate refresh token: %w", err)
	}
	plain = base64.RawURLEncoding.EncodeToString(b)
	return plain, hashRefreshToken(plain), nil
}

// issueRefresh membuat dan menyimpan refresh token baru. Mengembalikan "" kalau fitur tidak aktif.
func (s *AuthService) issueRefresh(ctx context.Context, userID string) (string, error) {
	if s.refresh == nil {
		return "", nil
	}
	plain, hash, err := newRefreshToken()
	if err != nil {
		return "", err
	}
	expiresAt := s.tokens.clock.Now().Add(s.refreshTTL)
	if err := s.refresh.Create(ctx, userID, hash, expiresAt); err != nil {
		return "", err
	}
	return plain, nil
}

// Refresh menukar refresh token lama dengan access token + refresh token baru (rotasi).
func (s *AuthService) Refresh(ctx context.Context, req model.RefreshRequest) (*model.LoginResponse, error) {
	if s.refresh == nil {
		return nil, errInvalidRefresh
	}
	plain := strings.TrimSpace(req.RefreshToken)
	if plain == "" {
		return nil, NewValidationError("Validasi gagal",
			model.FieldError{Field: "refresh_token", Message: "wajib diisi"})
	}

	userID, err := s.refresh.Consume(ctx, hashRefreshToken(plain), s.tokens.clock.Now())
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, errInvalidRefresh
		}
		return nil, err
	}

	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, errInvalidRefresh
		}
		return nil, err
	}

	access, err := s.tokens.Generate(user.ID, user.Role)
	if err != nil {
		return nil, err
	}
	refresh, err := s.issueRefresh(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	return &model.LoginResponse{
		AccessToken:  access,
		RefreshToken: refresh,
		TokenType:    "Bearer",
		ExpiresIn:    int(s.tokens.TTL().Seconds()),
		User:         toUserResponse(user),
	}, nil
}
