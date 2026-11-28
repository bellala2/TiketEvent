package service

import (
	"testing"
	"time"

	"github.com/bellala2/TiketEvent/internal/model"
)

func TestExpireBatch(t *testing.T) {
	e := newOrderEnv()
	e.addEvent(eventA, model.EventStatusPublished, 30*24*time.Hour, 5)
	e.addOrder("due-1", userA, eventA, model.OrderStatusPending, 2, -time.Minute)
	e.addOrder("due-2", userB, eventA, model.OrderStatusPending, 1, -5*time.Minute)
	e.addOrder("fresh", userA, eventA, model.OrderStatusPending, 1, 5*time.Minute)
	e.addOrder("paid", userB, eventA, model.OrderStatusPaid, 1, -time.Minute)
	e.addOrder("cancelled", userA, eventA, model.OrderStatusCancelled, 1, -time.Minute)
	svc := NewExpiryService(e.orders, e.stock, e.audit, fakeTx{}, e.clock)

	n, err := svc.ExpireBatch(bg, 100)
	if err != nil || n != 2 {
		t.Fatalf("ExpireBatch = (%d, %v), seharusnya (2, nil)", n, err)
	}

	want := map[string]string{
		"due-1": model.OrderStatusExpired, "due-2": model.OrderStatusExpired,
		"fresh": model.OrderStatusPending, "paid": model.OrderStatusPaid, "cancelled": model.OrderStatusCancelled,
	}
	for id, status := range want {
		if got := e.orders.byID[id].Status; got != status {
			t.Errorf("order %s berstatus %s, seharusnya %s", id, got, status)
		}
	}

	total := 0
	for _, r := range e.stock.released {
		total += r.qty
	}
	if len(e.stock.released) != 2 || total != 3 || e.stock.events[eventA].Available != 8 {
		t.Errorf("pengembalian tiket = %v (available %d), seharusnya 2 kali, total 3, available 8",
			e.stock.released, e.stock.events[eventA].Available)
	}

	if len(e.audit.entries) != 2 {
		t.Fatalf("audit log = %d, seharusnya 2", len(e.audit.entries))
	}
	for _, a := range e.audit.entries {
		if a.Action != "expire" || a.ActorType != model.ActorSystem || a.ActorID != "" || a.EntityType != model.EntityOrder {
			t.Errorf("audit salah: %+v (harus expire, actor_type system, tanpa actor_id)", a)
		}
	}

	// Menjalankan lagi tidak boleh meng-expire atau mengembalikan tiket untuk kedua kalinya.
	n, err = svc.ExpireBatch(bg, 100)
	if err != nil || n != 0 || len(e.stock.released) != 2 {
		t.Errorf("putaran kedua = (%d, %v), pengembalian %d kali; seharusnya (0, nil) dan tetap 2", n, err, len(e.stock.released))
	}
}

func TestExpireBatch_BatasBatch(t *testing.T) {
	e := newOrderEnv()
	e.addEvent(eventA, model.EventStatusPublished, 30*24*time.Hour, 0)
	for _, id := range []string{"o1", "o2", "o3"} {
		e.addOrder(id, userA, eventA, model.OrderStatusPending, 1, -time.Minute)
	}
	svc := NewExpiryService(e.orders, e.stock, e.audit, fakeTx{}, e.clock)

	for i, want := range []int{2, 1, 0} { // limit 2: dua, sisa satu, lalu habis
		n, err := svc.ExpireBatch(bg, 2)
		if err != nil || n != want {
			t.Fatalf("putaran %d = (%d, %v), seharusnya (%d, nil)", i+1, n, err, want)
		}
	}
}
