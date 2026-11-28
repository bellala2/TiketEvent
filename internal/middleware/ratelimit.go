package middleware

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/bellala2/TiketEvent/internal/clock"
	"github.com/bellala2/TiketEvent/internal/response"
	"github.com/bellala2/TiketEvent/internal/service"
)

type bucket struct {
	start time.Time
	count int
}

// RateLimiter membatasi jumlah request per IP dalam satu jendela waktu (fixed window).
// Disimpan di memori: cocok untuk satu instance. Untuk banyak instance, simpan hitungan di Redis.
type RateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	clock   clock.Clock
	entries map[string]*bucket
	calls   int
}

func NewRateLimiter(limit int, window time.Duration, clk clock.Clock) *RateLimiter {
	return &RateLimiter{limit: limit, window: window, clock: clk, entries: map[string]*bucket{}}
}

// allow mengembalikan (diizinkan, berapa lama lagi harus menunggu jika ditolak).
func (l *RateLimiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.clock.Now()
	l.calls++
	if l.calls%256 == 0 { // bersihkan entri lama sesekali supaya memori tidak membengkak
		for k, b := range l.entries {
			if now.Sub(b.start) >= l.window {
				delete(l.entries, k)
			}
		}
	}

	b, ok := l.entries[key]
	if !ok || now.Sub(b.start) >= l.window {
		l.entries[key] = &bucket{start: now, count: 1}
		return true, 0
	}
	if b.count >= l.limit {
		return false, l.window - now.Sub(b.start)
	}
	b.count++
	return true, 0
}

// Middleware menolak dengan 429 + header Retry-After kalau batas terlewati.
func (l *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowed, retry := l.allow(clientIP(r))
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(retry.Seconds()))))
			response.WriteError(w, service.NewError(service.CodeTooManyRequests, "Terlalu banyak percobaan, coba lagi nanti"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clientIP memakai alamat koneksi langsung (tanpa port). Di belakang reverse proxy,
// alamat ini adalah milik proxy; header X-Forwarded-For baru boleh dipercaya jika proxy-nya terpercaya.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
