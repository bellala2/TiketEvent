package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/bellala2/TiketEvent/internal/response"
	"github.com/bellala2/TiketEvent/internal/service"
)

type AuthUser struct {
	ID   string
	Role string
}

type ctxKey struct{}

type TokenParser interface {
	Parse(token string) (*service.Claims, error)
}

// UserFromContext dipakai untuk mengetahui siapa yang sedang request.
func UserFromContext(ctx context.Context) (AuthUser, bool) {
	u, ok := ctx.Value(ctxKey{}).(AuthUser)
	return u, ok
}

var errUnauthorized = service.NewError(service.CodeUnauthorized, "Token tidak valid atau sudah kedaluwarsa")

// userFromHeader memeriksa isi header "Authorization: Bearer <token>".
func userFromHeader(tokens TokenParser, header string) (AuthUser, bool) {
	scheme, tokenString, found := strings.Cut(header, " ")
	tokenString = strings.TrimSpace(tokenString)
	if !found || !strings.EqualFold(scheme, "Bearer") || tokenString == "" {
		return AuthUser{}, false
	}
	claims, err := tokens.Parse(tokenString)
	if err != nil {
		return AuthUser{}, false
	}
	return AuthUser{ID: claims.Subject, Role: claims.Role}, true
}

// Authenticate memeriksa header "Authorization: Bearer <token>".
// Authenticate: token WAJIB ada dan valid. Kalau tidak -> 401.
func Authenticate(tokens TokenParser) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := userFromHeader(tokens, r.Header.Get("Authorization"))
			if !ok {
				response.WriteError(w, errUnauthorized)
				return
			}
			ctx := context.WithValue(r.Context(), ctxKey{}, user)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

//baru
// OptionalAuthenticate: untuk endpoint yang terbuka untuk publik tapi
// tampil berbeda bagi admin (mis. GET /events).
//   - Tanpa header Authorization -> lanjut sebagai publik (tanpa identitas).
//   - Header ada tapi token rusak/kedaluwarsa -> 401 (bukan diam-diam dianggap publik).
func OptionalAuthenticate(tokens TokenParser) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := r.Header.Get("Authorization")
			if header == "" {
				next.ServeHTTP(w, r)
				return
			}
			user, ok := userFromHeader(tokens, header)
			if !ok {
				response.WriteError(w, errUnauthorized)
				return
			}
			ctx := context.WithValue(r.Context(), ctxKey{}, user)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}


func RequireRole(roles ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok {
				response.WriteError(w, errUnauthorized)
				return
			}
			for _, role := range roles {
				if user.Role == role {
					next.ServeHTTP(w, r)
					return
				}
			}
			response.WriteError(w, service.NewError(service.CodeForbidden, "Anda tidak memiliki akses ke resource ini"))
		})
	}
}
