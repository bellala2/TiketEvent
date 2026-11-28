package response

import (
	"net/http"

	"github.com/bellala2/TiketEvent/internal/service"
)

// Mendaftarkan kode error tambahan (bonus) ke tabel pemetaan tanpa mengubah response.go.
func init() {
	statusByCode[service.CodeTooManyRequests] = http.StatusTooManyRequests
}
