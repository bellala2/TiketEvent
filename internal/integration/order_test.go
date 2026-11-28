package integration

import (
	"fmt"
	"testing"
	"time"

	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/service"
)

const thirtyDays = 30 * 24 * time.Hour

// (a) Uji konkurensi kuota: available 10, 100 goroutine masing-masing memesan 1 tiket.
// Hasil wajib: tepat 10 sukses, 90 INSUFFICIENT_QUOTA, available akhir 0.
func TestConcurrency_NoOverselling(t *testing.T) {
	requireDB(t)
	resetDB(t)

	s := newStack(testDB, newTestClock(), 10)
	admin := seedUser(t, model.RoleAdmin)
	eventID := seedEvent(t, admin, 10, 10, model.EventStatusPublished, s.clock.Now().Add(thirtyDays))

	const n = 100
	customers := seedUsers(t, n, model.RoleCustomer) // 1 customer per goroutine, supaya batas 5/customer tidak ikut bermain
	results := make([]createResult, n)

	runConcurrently(n, func(i int) {
		o, replayed, err := s.orders.Create(bg, customers[i], fmt.Sprintf("key-%d", i),
			model.CreateOrderRequest{EventID: eventID, Quantity: 1})
		results[i] = createResult{o, replayed, err}
	})

	success, noQuota := 0, 0
	for i, r := range results {
		switch {
		case r.err == nil:
			success++
		case codeOf(r.err) == service.CodeInsufficientQuota:
			noQuota++
		default:
			t.Errorf("goroutine %d: error tak terduga: %v", i, r.err)
		}
	}

	if success != 10 {
		t.Errorf("sukses = %d, seharusnya tepat 10", success)
	}
	if noQuota != 90 {
		t.Errorf("INSUFFICIENT_QUOTA = %d, seharusnya tepat 90", noQuota)
	}
	if got := eventAvailable(t, eventID); got != 0 {
		t.Errorf("available akhir = %d, seharusnya 0", got)
	}
	if got := countOrders(t, eventID); got != 10 {
		t.Errorf("jumlah order di database = %d, seharusnya 10", got)
	}
}

// (b) Satu customer mengirim 5 request bersamaan, masing-masing 2 tiket.
// Total tiket yang berhasil tidak boleh lebih dari 5 -> hanya 2 request yang lolos (4 tiket).
func TestConcurrency_PerCustomerLimit(t *testing.T) {
	requireDB(t)
	resetDB(t)

	s := newStack(testDB, newTestClock(), 10)
	admin := seedUser(t, model.RoleAdmin)
	customer := seedUser(t, model.RoleCustomer)
	eventID := seedEvent(t, admin, 100, 100, model.EventStatusPublished, s.clock.Now().Add(thirtyDays))

	const n = 5
	results := make([]createResult, n)
	runConcurrently(n, func(i int) {
		// key berbeda: ini 5 request BERBEDA dari customer yang sama, bukan retry
		o, replayed, err := s.orders.Create(bg, customer, fmt.Sprintf("key-%d", i),
			model.CreateOrderRequest{EventID: eventID, Quantity: 2})
		results[i] = createResult{o, replayed, err}
	})

	success, limited := 0, 0
	for i, r := range results {
		switch {
		case r.err == nil:
			success++
		case codeOf(r.err) == service.CodeTicketLimit:
			limited++
		default:
			t.Errorf("request %d: error tak terduga: %v", i, r.err)
		}
	}

	if got := activeTickets(t, customer, eventID); got > 5 {
		t.Errorf("total tiket customer = %d, tidak boleh lebih dari 5", got)
	}
	if success != 2 || limited != 3 {
		t.Errorf("sukses=%d limit=%d, seharusnya 2 dan 3", success, limited)
	}
	// request yang ditolak TICKET_LIMIT_EXCEEDED tidak boleh meninggalkan stok yang terpotong
	if got := eventAvailable(t, eventID); got != 96 {
		t.Errorf("available = %d, seharusnya 96 (100 - 2 order x 2 tiket)", got)
	}
}

// (c) 10 request bersamaan dengan key dan body yang sama hanya menghasilkan 1 order.
func TestConcurrency_Idempotency(t *testing.T) {
	requireDB(t)
	resetDB(t)

	s := newStack(testDB, newTestClock(), 10)
	admin := seedUser(t, model.RoleAdmin)
	customer := seedUser(t, model.RoleCustomer)
	eventID := seedEvent(t, admin, 100, 100, model.EventStatusPublished, s.clock.Now().Add(thirtyDays))

	const n = 10
	results := make([]createResult, n)
	runConcurrently(n, func(i int) {
		o, replayed, err := s.orders.Create(bg, customer, "key-sama",
			model.CreateOrderRequest{EventID: eventID, Quantity: 1})
		results[i] = createResult{o, replayed, err}
	})

	created := 0
	for i, r := range results {
		switch {
		case r.err == nil && !r.replayed:
			created++
		case r.err == nil && r.replayed:
			// response ulangan: harus order yang sama
		case codeOf(r.err) == service.CodeRequestInProgress:
			// kalah balapan: boleh
		default:
			t.Errorf("request %d: error tak terduga: %v", i, r.err)
		}
	}

	if created != 1 {
		t.Errorf("request yang membuat order = %d, seharusnya tepat 1", created)
	}
	if got := countOrders(t, eventID); got != 1 {
		t.Errorf("order di database = %d, seharusnya 1", got)
	}
	if got := eventAvailable(t, eventID); got != 99 {
		t.Errorf("available = %d, seharusnya 99", got)
	}
}

// (d) Order yang lewat expires_at menjadi expired, kuota kembali, audit log actor_type=system.
func TestExpiry_ExpiresOrderAndReturnsQuota(t *testing.T) {
	requireDB(t)
	resetDB(t)

	s := newStack(testDB, newTestClock(), 10)
	admin := seedUser(t, model.RoleAdmin)
	customer := seedUser(t, model.RoleCustomer)
	eventID := seedEvent(t, admin, 10, 10, model.EventStatusPublished, s.clock.Now().Add(thirtyDays))

	order, _, err := s.orders.Create(bg, customer, "k1", model.CreateOrderRequest{EventID: eventID, Quantity: 3})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	if got := eventAvailable(t, eventID); got != 7 {
		t.Fatalf("available setelah order = %d, seharusnya 7", got)
	}

	// belum lewat 15 menit: tidak boleh di-expire
	s.clock.Advance(14 * time.Minute)
	if n, err := s.expiry.ExpireBatch(bg, 100); err != nil || n != 0 {
		t.Fatalf("ExpireBatch sebelum waktunya: n=%d err=%v, seharusnya 0 dan nil", n, err)
	}

	s.clock.Advance(2 * time.Minute) // total 16 menit
	n, err := s.expiry.ExpireBatch(bg, 100)
	if err != nil || n != 1 {
		t.Fatalf("ExpireBatch: n=%d err=%v, seharusnya 1 dan nil", n, err)
	}

	if got := orderStatus(t, order.ID); got != model.OrderStatusExpired {
		t.Errorf("status order = %s, seharusnya expired", got)
	}
	if got := eventAvailable(t, eventID); got != 10 {
		t.Errorf("available = %d, seharusnya kembali 10", got)
	}
	if got := countAudit(t, order.ID, "expire", model.ActorSystem); got != 1 {
		t.Errorf("audit log expire (system) = %d, seharusnya 1", got)
	}

	// dijalankan lagi: tidak boleh expire dua kali / mengembalikan kuota dua kali
	if n, _ := s.expiry.ExpireBatch(bg, 100); n != 0 {
		t.Errorf("ExpireBatch kedua memproses %d order, seharusnya 0", n)
	}
	if got := eventAvailable(t, eventID); got != 10 {
		t.Errorf("available setelah expire kedua = %d, seharusnya tetap 10", got)
	}
}

// Dua "instance" worker berjalan bersamaan: tiap order hanya boleh di-expire sekali.
func TestExpiry_TwoWorkersNoDoubleExpire(t *testing.T) {
	requireDB(t)
	resetDB(t)

	s := newStack(testDB, newTestClock(), 10)
	admin := seedUser(t, model.RoleAdmin)
	const n = 30
	eventID := seedEvent(t, admin, n, n, model.EventStatusPublished, s.clock.Now().Add(thirtyDays))

	customers := seedUsers(t, n, model.RoleCustomer)
	ids := make([]string, n)
	for i, c := range customers {
		o, _, err := s.orders.Create(bg, c, "k", model.CreateOrderRequest{EventID: eventID, Quantity: 1})
		if err != nil {
			t.Fatalf("create order %d: %v", i, err)
		}
		ids[i] = o.ID
	}
	if got := eventAvailable(t, eventID); got != 0 {
		t.Fatalf("available = %d, seharusnya 0", got)
	}

	s.clock.Advance(20 * time.Minute)

	// batch kecil (7) supaya dua worker harus berbagi pekerjaan
	runConcurrently(2, func(int) {
		for {
			done, err := s.expiry.ExpireBatch(bg, 7)
			if err != nil {
				t.Errorf("ExpireBatch: %v", err)
				return
			}
			if done == 0 {
				return
			}
		}
	})

	if got := eventAvailable(t, eventID); got != n {
		t.Errorf("available = %d, seharusnya %d (tiap order kembali tepat sekali)", got, n)
	}
	for _, id := range ids {
		if got := countAudit(t, id, "expire", model.ActorSystem); got != 1 {
			t.Errorf("order %s: audit expire = %d, seharusnya 1", id, got)
		}
	}
}

// (e) Pay dan expire pada order yang sama secara bersamaan: hanya satu pemenang,
// kuota tidak boleh kembali dua kali / tidak kembali padahal order expired.
func TestConcurrency_PayVsExpire(t *testing.T) {
	requireDB(t)
	resetDB(t)

	// dua stack dengan jam berbeda pada database yang sama:
	// customer membayar di menit ke-1 (masih valid), worker expiry berjalan di menit ke-16 (sudah lewat).
	base := time.Now().UTC().Truncate(time.Second)
	payClock := &testClock{now: base}
	expClock := &testClock{now: base.Add(16 * time.Minute)}
	payStack := newStack(testDB, payClock, 10)
	expStack := newStack(testDB, expClock, 10)

	admin := seedUser(t, model.RoleAdmin)
	eventID := seedEvent(t, admin, 100, 100, model.EventStatusPublished, base.Add(thirtyDays))

	const rounds = 30
	paidWins, expiredWins := 0, 0
	for i := 0; i < rounds; i++ {
		customer := seedUser(t, model.RoleCustomer)
		o, _, err := payStack.orders.Create(bg, customer, "k", model.CreateOrderRequest{EventID: eventID, Quantity: 1})
		if err != nil {
			t.Fatalf("round %d create: %v", i, err)
		}

		availBefore := eventAvailable(t, eventID) // sudah termasuk order ini

		runConcurrently(2, func(w int) {
			if w == 0 {
				_, _ = payStack.orders.Pay(bg, customer, o.ID)
			} else {
				_, _ = expStack.expiry.ExpireBatch(bg, 100)
			}
		})

		switch st := orderStatus(t, o.ID); st {
		case model.OrderStatusPaid:
			paidWins++
			if got := eventAvailable(t, eventID); got != availBefore {
				t.Errorf("round %d: paid tapi available %d -> %d (tidak boleh berubah)", i, availBefore, got)
			}
			if got := countAudit(t, o.ID, "expire", model.ActorSystem); got != 0 {
				t.Errorf("round %d: paid tapi ada audit expire", i)
			}
		case model.OrderStatusExpired:
			expiredWins++
			if got := eventAvailable(t, eventID); got != availBefore+1 {
				t.Errorf("round %d: expired, available %d -> %d (harus naik tepat 1)", i, availBefore, got)
			}
			if got := countAudit(t, o.ID, "pay", model.ActorUser); got != 0 {
				t.Errorf("round %d: expired tapi ada audit pay", i)
			}
		default:
			t.Errorf("round %d: status akhir %q, seharusnya paid atau expired", i, st)
		}
	}
	t.Logf("pemenang: paid=%d expired=%d dari %d ronde", paidWins, expiredWins, rounds)
}
