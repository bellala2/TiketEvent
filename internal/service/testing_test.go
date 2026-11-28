package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/repository"
)

const (
	eventA = "11111111-1111-4111-8111-111111111111"
	userA  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	userB  = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

var bg = context.Background()

// ---------- jam palsu: waktu bisa dimajukan tanpa menunggu ----------

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

// ---------- transaksi palsu: langsung menjalankan fungsinya (tanpa rollback) ----------

type fakeTx struct{}

func (fakeTx) WithTx(ctx context.Context, fn func(ctx context.Context) error) error { return fn(ctx) }

// ---------- audit log palsu ----------

type fakeAudit struct{ entries []model.AuditEntry }

func (a *fakeAudit) Create(_ context.Context, e model.AuditEntry) error {
	a.entries = append(a.entries, e)
	return nil
}

func (a *fakeAudit) actions() []string {
	out := make([]string, 0, len(a.entries))
	for _, e := range a.entries {
		out = append(out, e.Action)
	}
	return out
}

// ---------- repository order palsu (memenuhi OrderRepository dan ExpiryRepository) ----------

type fakeOrders struct {
	byID map[string]*model.Order
	seq  int
}

func newFakeOrders() *fakeOrders { return &fakeOrders{byID: map[string]*model.Order{}} }

func (f *fakeOrders) add(o model.Order) {
	c := o
	f.byID[o.ID] = &c
}

func (f *fakeOrders) LockCustomer(context.Context, string) error { return nil }

func (f *fakeOrders) ActiveTickets(_ context.Context, userID, eventID string) (int, error) {
	total := 0
	for _, o := range f.byID {
		if o.UserID == userID && o.Event.ID == eventID &&
			(o.Status == model.OrderStatusPending || o.Status == model.OrderStatusPaid) {
			total += o.Quantity
		}
	}
	return total, nil
}

func (f *fakeOrders) Create(_ context.Context, o *model.Order) error {
	f.seq++
	o.ID = fmt.Sprintf("order-%d", f.seq)
	o.Status = model.OrderStatusPending
	c := *o
	f.byID[o.ID] = &c
	return nil
}

func (f *fakeOrders) GetByID(_ context.Context, id string) (*model.Order, error) {
	o, ok := f.byID[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	c := *o
	return &c, nil
}

func (f *fakeOrders) GetByIDForUpdate(ctx context.Context, id string) (*model.Order, error) {
	return f.GetByID(ctx, id)
}

func (f *fakeOrders) List(context.Context, model.OrderFilter) ([]model.Order, int, error) {
	return nil, 0, nil
}

func (f *fakeOrders) setStatus(id, status string, at time.Time, setPaid bool) (*model.Order, error) {
	o, ok := f.byID[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	o.Status = status
	t := at
	if setPaid {
		o.PaidAt = &t
	} else if status == model.OrderStatusCancelled {
		o.CancelledAt = &t
	}
	c := *o
	return &c, nil
}

func (f *fakeOrders) MarkPaid(_ context.Context, id string, at time.Time) (*model.Order, error) {
	return f.setStatus(id, model.OrderStatusPaid, at, true)
}

func (f *fakeOrders) MarkCancelled(_ context.Context, id string, at time.Time) (*model.Order, error) {
	return f.setStatus(id, model.OrderStatusCancelled, at, false)
}

func (f *fakeOrders) MarkExpired(_ context.Context, id string) (*model.Order, error) {
	return f.setStatus(id, model.OrderStatusExpired, time.Time{}, false)
}

func (f *fakeOrders) LockExpired(_ context.Context, now time.Time, limit int) ([]model.Order, error) {
	ids := make([]string, 0, len(f.byID))
	for id := range f.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids) // urutan tetap supaya test deterministik
	out := []model.Order{}
	for _, id := range ids {
		o := f.byID[id]
		if o.Status == model.OrderStatusPending && !o.ExpiresAt.After(now) {
			out = append(out, *o)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

// ---------- stok tiket palsu (memenuhi StockRepository dan TicketReleaser) ----------

type release struct {
	eventID string
	qty     int
}

type fakeStock struct {
	events   map[string]*model.Event
	released []release
}

func (s *fakeStock) ReserveTickets(_ context.Context, eventID string, qty int, now time.Time) (*repository.Reservation, error) {
	e, ok := s.events[eventID]
	switch {
	case !ok || e.Status != model.EventStatusPublished:
		return nil, repository.ErrNotFound
	case !e.StartAt.After(now):
		return nil, repository.ErrEventStarted
	case e.Available < qty:
		return nil, &repository.InsufficientQuotaError{Available: e.Available}
	}
	e.Available -= qty
	return &repository.Reservation{EventID: e.ID, Name: e.Name, StartAt: e.StartAt, UnitPrice: "75000.00"}, nil
}

func (s *fakeStock) ReleaseTickets(_ context.Context, eventID string, qty int) error {
	e, ok := s.events[eventID]
	if !ok {
		return repository.ErrNotFound
	}
	e.Available += qty
	s.released = append(s.released, release{eventID: eventID, qty: qty})
	return nil
}

func (s *fakeStock) GetByIDForUpdate(_ context.Context, id string) (*model.Event, error) {
	e, ok := s.events[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	c := *e
	return &c, nil
}

// ---------- penyimpanan Idempotency-Key palsu ----------

type fakeKeys struct {
	recs     map[string]*model.IdempotencyRecord
	released int
}

func newFakeKeys() *fakeKeys { return &fakeKeys{recs: map[string]*model.IdempotencyRecord{}} }

func keyOf(userID, key string) string { return userID + "|" + key }

func (f *fakeKeys) Claim(_ context.Context, userID, key, hash string) (bool, error) {
	id := keyOf(userID, key)
	if _, exists := f.recs[id]; exists {
		return false, nil
	}
	f.recs[id] = &model.IdempotencyRecord{RequestHash: hash}
	return true, nil
}

func (f *fakeKeys) Get(_ context.Context, userID, key string) (*model.IdempotencyRecord, error) {
	r, ok := f.recs[keyOf(userID, key)]
	if !ok {
		return nil, repository.ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeKeys) Complete(_ context.Context, userID, key string, status int, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	r := f.recs[keyOf(userID, key)]
	r.ResponseStatus = &status
	r.ResponseBody = b
	return nil
}

func (f *fakeKeys) Release(_ context.Context, userID, key string) error {
	id := keyOf(userID, key)
	if r, ok := f.recs[id]; ok && r.ResponseStatus == nil {
		delete(f.recs, id)
	}
	f.released++
	return nil
}

// ---------- lingkungan siap pakai untuk test order ----------

type orderEnv struct {
	svc    *OrderService
	orders *fakeOrders
	stock  *fakeStock
	keys   *fakeKeys
	audit  *fakeAudit
	clock  *fakeClock
}

func newOrderEnv() *orderEnv {
	clk := &fakeClock{now: time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)}
	e := &orderEnv{
		orders: newFakeOrders(),
		stock:  &fakeStock{events: map[string]*model.Event{}},
		keys:   newFakeKeys(),
		audit:  &fakeAudit{},
		clock:  clk,
	}
	e.svc = NewOrderService(e.orders, e.stock, e.audit, e.keys, fakeTx{}, clk)
	return e
}

func (e *orderEnv) addEvent(id, status string, startsIn time.Duration, available int) {
	e.stock.events[id] = &model.Event{
		ID: id, Name: "Event " + id[:4], Status: status,
		StartAt: e.clock.Now().Add(startsIn), Quota: 100, Available: available,
	}
}

func (e *orderEnv) addOrder(id, userID, eventID, status string, qty int, expiresIn time.Duration) {
	e.orders.add(model.Order{
		ID: id, UserID: userID, Event: model.OrderEvent{ID: eventID},
		Quantity: qty, Status: status, ExpiresAt: e.clock.Now().Add(expiresIn),
	})
}

// ---------- pembantu pemeriksaan ----------

func codeOf(err error) string {
	var ae *AppError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func fieldsOf(details []model.FieldError) []string {
	out := make([]string, 0, len(details))
	for _, d := range details {
		out = append(out, d.Field)
	}
	sort.Strings(out)
	return out
}

func detailFields(err error) []string {
	var ae *AppError
	if !errors.As(err, &ae) {
		return nil
	}
	return fieldsOf(ae.Details)
}
