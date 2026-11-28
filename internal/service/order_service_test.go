package service

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bellala2/TiketEvent/internal/model"
)

func TestOrderCreate_Validasi(t *testing.T) {
	cases := []struct {
		name       string
		req        model.CreateOrderRequest
		wantFields []string
	}{
		{"event_id bukan UUID", model.CreateOrderRequest{EventID: "bukan-uuid", Quantity: 1}, []string{"event_id"}},
		{"quantity 0", model.CreateOrderRequest{EventID: eventA, Quantity: 0}, []string{"quantity"}},
		{"quantity 6", model.CreateOrderRequest{EventID: eventA, Quantity: 6}, []string{"quantity"}},
		{"keduanya salah", model.CreateOrderRequest{EventID: "", Quantity: 9}, []string{"event_id", "quantity"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newOrderEnv()
			_, _, err := e.svc.Create(bg, userA, "key-1", tc.req)
			if got := codeOf(err); got != CodeValidation {
				t.Fatalf("kode = %q, seharusnya %q", got, CodeValidation)
			}
			if got := detailFields(err); !slices.Equal(got, tc.wantFields) {
				t.Errorf("field salah = %v, seharusnya %v", got, tc.wantFields)
			}
			if len(e.keys.recs) != 0 {
				t.Error("Idempotency-Key tidak boleh terpakai oleh request yang gagal validasi")
			}
		})
	}
}

func TestOrderCreate_Skenario(t *testing.T) {
	published := model.EventStatusPublished
	month := 30 * 24 * time.Hour

	cases := []struct {
		name     string
		setup    func(e *orderEnv)
		qty      int
		wantCode string // "" = sukses
		wantMsg  string
	}{
		{"sukses", func(e *orderEnv) { e.addEvent(eventA, published, month, 10) }, 2, "", ""},
		{"event tidak ada", func(e *orderEnv) {}, 1, CodeNotFound, ""},
		{"event masih draft dianggap tidak ada", func(e *orderEnv) {
			e.addEvent(eventA, model.EventStatusDraft, month, 10)
		}, 1, CodeNotFound, ""},
		{"event sudah dimulai", func(e *orderEnv) { e.addEvent(eventA, published, -time.Hour, 10) }, 1, CodeInvalidState, ""},
		{"stok kurang", func(e *orderEnv) { e.addEvent(eventA, published, month, 1) }, 2, CodeInsufficientQuota, "tersedia 1 tiket"},
		{"total tiket melebihi 5", func(e *orderEnv) {
			e.addEvent(eventA, published, month, 10)
			e.addOrder("o1", userA, eventA, model.OrderStatusPending, 4, 10*time.Minute)
		}, 2, CodeTicketLimit, ""},
		{"tepat 5 tiket masih boleh", func(e *orderEnv) {
			e.addEvent(eventA, published, month, 10)
			e.addOrder("o1", userA, eventA, model.OrderStatusPaid, 3, 10*time.Minute)
		}, 2, "", ""},
		{"order cancelled dan expired tidak dihitung", func(e *orderEnv) {
			e.addEvent(eventA, published, month, 10)
			e.addOrder("o1", userA, eventA, model.OrderStatusCancelled, 3, -time.Hour)
			e.addOrder("o2", userA, eventA, model.OrderStatusExpired, 2, -time.Hour)
		}, 5, "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newOrderEnv()
			tc.setup(e)
			order, replayed, err := e.svc.Create(bg, userA, "key-1", model.CreateOrderRequest{EventID: eventA, Quantity: tc.qty})

			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("error tak terduga: %v", err)
				}
				if replayed {
					t.Error("replayed seharusnya false")
				}
				if order.Status != model.OrderStatusPending || order.Quantity != tc.qty {
					t.Errorf("order = status %s qty %d", order.Status, order.Quantity)
				}
				if want := e.clock.Now().Add(15 * time.Minute); !order.ExpiresAt.Equal(want) {
					t.Errorf("expires_at = %v, seharusnya %v (15 menit setelah dibuat)", order.ExpiresAt, want)
				}
				if got := e.stock.events[eventA].Available; got != 10-tc.qty {
					t.Errorf("available = %d, seharusnya %d", got, 10-tc.qty)
				}
				if got := e.audit.actions(); !slices.Equal(got, []string{"create"}) {
					t.Errorf("audit = %v, seharusnya [create]", got)
				}
				return
			}

			if got := codeOf(err); got != tc.wantCode {
				t.Fatalf("kode = %q, seharusnya %q (err: %v)", got, tc.wantCode, err)
			}
			if tc.wantMsg != "" && !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("pesan %q tidak mengandung %q", err.Error(), tc.wantMsg)
			}
			if e.keys.released != 1 {
				t.Error("request yang gagal harus melepas Idempotency-Key supaya bisa dicoba ulang")
			}
		})
	}
}

func TestOrderCreate_Idempotency(t *testing.T) {
	req := model.CreateOrderRequest{EventID: eventA, Quantity: 2}
	setup := func() *orderEnv {
		e := newOrderEnv()
		e.addEvent(eventA, model.EventStatusPublished, 30*24*time.Hour, 10)
		return e
	}

	t.Run("request yang sama dikirim ulang mengembalikan order pertama", func(t *testing.T) {
		e := setup()
		first, replayed, err := e.svc.Create(bg, userA, "key-1", req)
		if err != nil || replayed {
			t.Fatalf("request pertama: err=%v replayed=%v", err, replayed)
		}
		second, replayed, err := e.svc.Create(bg, userA, "key-1", req)
		if err != nil || !replayed {
			t.Fatalf("request kedua: err=%v replayed=%v (seharusnya replayed)", err, replayed)
		}
		if second.ID != first.ID {
			t.Errorf("ID order berbeda: %s vs %s", second.ID, first.ID)
		}
		if got := e.stock.events[eventA].Available; got != 8 {
			t.Errorf("available = %d, stok hanya boleh berkurang sekali (8)", got)
		}
		if len(e.orders.byID) != 1 {
			t.Errorf("jumlah order = %d, seharusnya 1", len(e.orders.byID))
		}
	})

	t.Run("key sama body berbeda ditolak 422", func(t *testing.T) {
		e := setup()
		if _, _, err := e.svc.Create(bg, userA, "key-1", req); err != nil {
			t.Fatal(err)
		}
		_, _, err := e.svc.Create(bg, userA, "key-1", model.CreateOrderRequest{EventID: eventA, Quantity: 3})
		if got := codeOf(err); got != CodeIdempotencyReused {
			t.Errorf("kode = %q, seharusnya %q", got, CodeIdempotencyReused)
		}
	})

	t.Run("key yang masih diproses ditolak 409", func(t *testing.T) {
		e := setup()
		hash, err := requestHash(eventA, 2)
		if err != nil {
			t.Fatal(err)
		}
		e.keys.recs[keyOf(userA, "key-1")] = &model.IdempotencyRecord{RequestHash: hash} // klaim ada, response belum ada
		_, _, err = e.svc.Create(bg, userA, "key-1", req)
		if got := codeOf(err); got != CodeRequestInProgress {
			t.Errorf("kode = %q, seharusnya %q", got, CodeRequestInProgress)
		}
		if len(e.orders.byID) != 0 {
			t.Error("tidak boleh ada order baru")
		}
	})

	t.Run("request gagal melepas key sehingga boleh diulang", func(t *testing.T) {
		e := newOrderEnv() // event belum ada -> 404
		if _, _, err := e.svc.Create(bg, userA, "key-1", req); codeOf(err) != CodeNotFound {
			t.Fatalf("kode = %q, seharusnya NOT_FOUND", codeOf(err))
		}
		if len(e.keys.recs) != 0 {
			t.Fatal("key seharusnya sudah dilepas")
		}
		e.addEvent(eventA, model.EventStatusPublished, 30*24*time.Hour, 10)
		order, replayed, err := e.svc.Create(bg, userA, "key-1", req)
		if err != nil || replayed || order == nil {
			t.Errorf("percobaan ulang: err=%v replayed=%v", err, replayed)
		}
	})

	t.Run("key yang sama milik user berbeda tidak bentrok", func(t *testing.T) {
		e := setup()
		a, _, errA := e.svc.Create(bg, userA, "key-1", req)
		b, _, errB := e.svc.Create(bg, userB, "key-1", req)
		if errA != nil || errB != nil {
			t.Fatalf("errA=%v errB=%v", errA, errB)
		}
		if a.ID == b.ID {
			t.Error("dua user berbeda harus mendapat order berbeda")
		}
	})
}

func TestOrderPay_Transisi(t *testing.T) {
	cases := []struct {
		name      string
		userID    string
		orderID   string
		status    string
		expiresIn time.Duration
		wantCode  string
		wantMsg   string
	}{
		{"pending dan belum lewat waktu", userA, "o1", model.OrderStatusPending, 5 * time.Minute, "", ""},
		{"pending tetapi sudah lewat batas waktu", userA, "o1", model.OrderStatusPending, -time.Second, CodeInvalidState, "batas waktu"},
		{"sudah paid", userA, "o1", model.OrderStatusPaid, 5 * time.Minute, CodeInvalidState, "berstatus paid"},
		{"sudah cancelled", userA, "o1", model.OrderStatusCancelled, 5 * time.Minute, CodeInvalidState, "berstatus cancelled"},
		{"sudah expired", userA, "o1", model.OrderStatusExpired, -time.Minute, CodeInvalidState, "berstatus expired"},
		{"order milik customer lain", userB, "o1", model.OrderStatusPending, 5 * time.Minute, CodeNotFound, ""},
		{"order tidak ada", userA, "tidak-ada", model.OrderStatusPending, 5 * time.Minute, CodeNotFound, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newOrderEnv()
			e.addOrder("o1", userA, eventA, tc.status, 2, tc.expiresIn)

			got, err := e.svc.Pay(bg, tc.userID, tc.orderID)

			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("error tak terduga: %v", err)
				}
				if got.Status != model.OrderStatusPaid || got.PaidAt == nil {
					t.Errorf("hasil = status %s paid_at %v", got.Status, got.PaidAt)
				}
				if a := e.audit.actions(); !slices.Equal(a, []string{"pay"}) {
					t.Errorf("audit = %v, seharusnya [pay]", a)
				}
				return
			}
			if c := codeOf(err); c != tc.wantCode {
				t.Fatalf("kode = %q, seharusnya %q (err: %v)", c, tc.wantCode, err)
			}
			if tc.wantMsg != "" && !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("pesan %q tidak mengandung %q", err.Error(), tc.wantMsg)
			}
			if len(e.audit.entries) != 0 {
				t.Error("pembayaran yang gagal tidak boleh tercatat di audit log")
			}
			if o, ok := e.orders.byID["o1"]; ok && o.Status != tc.status {
				t.Errorf("status order berubah menjadi %s padahal pembayaran ditolak", o.Status)
			}
		})
	}
}

func TestOrderCancel_Transisi(t *testing.T) {
	cases := []struct {
		name          string
		userID        string
		status        string
		eventStartsIn time.Duration
		wantCode      string
	}{
		{"pending boleh dibatalkan", userA, model.OrderStatusPending, 24 * time.Hour, ""},
		{"paid boleh dibatalkan", userA, model.OrderStatusPaid, 24 * time.Hour, ""},
		{"cancelled tidak bisa dibatalkan lagi", userA, model.OrderStatusCancelled, 24 * time.Hour, CodeInvalidState},
		{"expired tidak bisa dibatalkan", userA, model.OrderStatusExpired, 24 * time.Hour, CodeInvalidState},
		{"event sudah dimulai", userA, model.OrderStatusPending, -time.Hour, CodeInvalidState},
		{"order milik customer lain", userB, model.OrderStatusPending, 24 * time.Hour, CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newOrderEnv()
			e.addEvent(eventA, model.EventStatusPublished, tc.eventStartsIn, 7)
			e.addOrder("o1", userA, eventA, tc.status, 3, time.Hour)

			got, err := e.svc.Cancel(bg, tc.userID, "o1")

			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("error tak terduga: %v", err)
				}
				if got.Status != model.OrderStatusCancelled || got.CancelledAt == nil {
					t.Errorf("hasil = status %s cancelled_at %v", got.Status, got.CancelledAt)
				}
				if len(e.stock.released) != 1 || e.stock.released[0].qty != 3 {
					t.Errorf("pengembalian tiket = %v, seharusnya tepat satu kali sebanyak 3", e.stock.released)
				}
				if a := e.stock.events[eventA].Available; a != 10 {
					t.Errorf("available = %d, seharusnya 10 (7 + 3)", a)
				}
				if a := e.audit.actions(); !slices.Equal(a, []string{"cancel"}) {
					t.Errorf("audit = %v, seharusnya [cancel]", a)
				}
				return
			}
			if c := codeOf(err); c != tc.wantCode {
				t.Fatalf("kode = %q, seharusnya %q (err: %v)", c, tc.wantCode, err)
			}
			if len(e.stock.released) != 0 {
				t.Errorf("tiket tidak boleh dikembalikan saat pembatalan ditolak: %v", e.stock.released)
			}
		})
	}
}
