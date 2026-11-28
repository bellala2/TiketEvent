package service

import "testing"

func TestNewRefreshToken(t *testing.T) {
	p1, h1, err := newRefreshToken()
	if err != nil {
		t.Fatal(err)
	}
	p2, _, _ := newRefreshToken()
	if p1 == p2 {
		t.Fatal("dua token harus berbeda")
	}
	if hashRefreshToken(p1) != h1 || len(h1) != 64 {
		t.Fatalf("hash tidak sesuai: %q", h1)
	}
}
