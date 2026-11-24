package repository

import (
	"strings"
	"time"
)

// utcSecond menyeragamkan waktu dari database: UTC dan tanpa pecahan detik,
// supaya JSON-nya berbentuk 2026-12-20T12:00:00Z.
func utcSecond(t time.Time) time.Time {
	return t.UTC().Truncate(time.Second)
}

// escapeLike mengamankan karakter spesial LIKE (% dan _) dari input user.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
