// Package logging mengatur format log aplikasi (log/slog).
package logging

import (
	"log/slog"
	"os"
	"strings"
)

// Setup memilih format log: "json" (untuk server/produksi) atau lainnya = teks yang mudah dibaca.
func Setup(format string) {
	var h slog.Handler
	if strings.EqualFold(strings.TrimSpace(format), "json") {
		h = slog.NewJSONHandler(os.Stdout, nil)
	} else {
		h = slog.NewTextHandler(os.Stdout, nil)
	}
	slog.SetDefault(slog.New(h))
}
