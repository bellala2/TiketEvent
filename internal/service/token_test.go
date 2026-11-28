package service

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestTokenManager(t *testing.T) {
	clk := &fakeClock{now: time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)}
	tm := NewTokenManager("rahasia-uji-minimal-16-karakter", time.Hour, clk)

	token, err := tm.Generate("user-1", "customer")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("token valid memuat sub dan role", func(t *testing.T) {
		claims, err := tm.Parse(token)
		if err != nil {
			t.Fatalf("seharusnya valid: %v", err)
		}
		if claims.Subject != "user-1" || claims.Role != "customer" {
			t.Errorf("claims = %q / %q", claims.Subject, claims.Role)
		}
	})

	t.Run("masih valid pada menit ke-59", func(t *testing.T) {
		later := &fakeClock{now: clk.now.Add(59 * time.Minute)}
		if _, err := NewTokenManager("rahasia-uji-minimal-16-karakter", time.Hour, later).Parse(token); err != nil {
			t.Errorf("seharusnya masih valid: %v", err)
		}
	})

	t.Run("kedaluwarsa setelah 1 jam", func(t *testing.T) {
		later := &fakeClock{now: clk.now.Add(61 * time.Minute)}
		if _, err := NewTokenManager("rahasia-uji-minimal-16-karakter", time.Hour, later).Parse(token); err == nil {
			t.Error("token yang sudah lewat 1 jam seharusnya ditolak")
		}
	})

	t.Run("secret berbeda ditolak", func(t *testing.T) {
		other := NewTokenManager("secret-lain-yang-juga-panjang", time.Hour, clk)
		if _, err := other.Parse(token); err == nil {
			t.Error("token dengan tanda tangan berbeda seharusnya ditolak")
		}
	})

	t.Run("token yang diubah ditolak", func(t *testing.T) {
		tampered := token[:len(token)-1] + "X"
		if tampered == token {
			tampered = token[:len(token)-1] + "Y"
		}
		if _, err := tm.Parse(tampered); err == nil {
			t.Error("token yang dimodifikasi seharusnya ditolak")
		}
	})

	t.Run("algoritma none ditolak", func(t *testing.T) {
		claims := Claims{Role: "admin", RegisteredClaims: jwt.RegisteredClaims{
			Subject: "user-1", ExpiresAt: jwt.NewNumericDate(clk.now.Add(time.Hour)),
		}}
		none, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tm.Parse(none); err == nil {
			t.Error("token tanpa tanda tangan (alg none) seharusnya ditolak")
		}
	})

	for _, garbage := range []string{"", "bukan-token", "a.b.c"} {
		if _, err := tm.Parse(garbage); err == nil {
			t.Errorf("Parse(%q) seharusnya error", garbage)
		}
	}
}
