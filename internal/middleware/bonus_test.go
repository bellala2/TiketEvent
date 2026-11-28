package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

type testClock struct{ now time.Time }

func (c *testClock) Now() time.Time { return c.now }

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
}

func call(h http.Handler, remote string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/x", nil)
	req.RemoteAddr = remote
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRateLimiter(t *testing.T) {
	clk := &testClock{now: time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)}
	h := NewRateLimiter(5, time.Minute, clk).Middleware(okHandler())

	for i := 1; i <= 5; i++ {
		if got := call(h, "1.1.1.1:1000", nil).Code; got != http.StatusOK {
			t.Fatalf("percobaan ke-%d: status %d, seharusnya 200", i, got)
		}
	}

	rec := call(h, "1.1.1.1:1000", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("percobaan ke-6: status %d, seharusnya 429", rec.Code)
	}
	if ra, _ := strconv.Atoi(rec.Header().Get("Retry-After")); ra < 1 || ra > 60 {
		t.Errorf("Retry-After = %q, seharusnya 1-60 detik", rec.Header().Get("Retry-After"))
	}
	var body struct {
		Success bool `json:"success"`
		Error   struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Success || body.Error.Code != "TOO_MANY_REQUESTS" {
		t.Errorf("body = %s, seharusnya envelope error TOO_MANY_REQUESTS", rec.Body.String())
	}

	if got := call(h, "2.2.2.2:1000", nil).Code; got != http.StatusOK {
		t.Errorf("IP lain tidak boleh terpengaruh, status %d", got)
	}
	if got := call(h, "1.1.1.1:2000", nil).Code; got != http.StatusTooManyRequests {
		t.Errorf("port berbeda dari IP yang sama tetap dihitung, status %d", got)
	}

	clk.now = clk.now.Add(61 * time.Second) // jendela baru
	if got := call(h, "1.1.1.1:1000", nil).Code; got != http.StatusOK {
		t.Errorf("setelah jendela berlalu seharusnya boleh lagi, status %d", got)
	}
}

func TestRequestID(t *testing.T) {
	var seen string
	h := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = RequestIDFromContext(r.Context())
	}))

	rec := call(h, "1.1.1.1:1", nil)
	if id := rec.Header().Get(RequestIDHeader); id == "" || id != seen || len(id) != 16 {
		t.Errorf("ID dibuat server: header=%q context=%q", id, seen)
	}

	rec = call(h, "1.1.1.1:1", map[string]string{RequestIDHeader: "abc-123_X"})
	if id := rec.Header().Get(RequestIDHeader); id != "abc-123_X" || seen != "abc-123_X" {
		t.Errorf("ID dari client yang valid harus dipakai: header=%q context=%q", id, seen)
	}

	rec = call(h, "1.1.1.1:1", map[string]string{RequestIDHeader: "jahat id dengan spasi"})
	if id := rec.Header().Get(RequestIDHeader); id == "jahat id dengan spasi" || len(id) != 16 {
		t.Errorf("ID tidak valid harus diganti: %q", id)
	}
}

func TestRecoverer(t *testing.T) {
	h := Recoverer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("rahasia-internal") }))
	rec := call(h, "1.1.1.1:1", nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, seharusnya 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "rahasia-internal") {
		t.Error("detail panic tidak boleh bocor ke client")
	}
	if !strings.Contains(rec.Body.String(), "INTERNAL_ERROR") {
		t.Errorf("body = %s, seharusnya envelope INTERNAL_ERROR", rec.Body.String())
	}
}
