package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bellala2/TiketEvent/internal/clock"
	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/repository"
)

// Interface-interface kecil di bawah ini memudahkan unit test (bisa ditiru).

type EventRepository interface {
	Create(ctx context.Context, e *model.Event, createdBy string) error
	GetByID(ctx context.Context, id string) (*model.Event, error)
	GetByIDForUpdate(ctx context.Context, id string) (*model.Event, error)
	List(ctx context.Context, f model.EventFilter) ([]model.Event, int, error)
	Update(ctx context.Context, id string, e *model.Event, expectedVersion int) (*model.Event, error)
	Publish(ctx context.Context, id string) (*model.Event, error)
	Cancel(ctx context.Context, id string, restoreTickets int) (*model.Event, error)
}

type OrderCanceller interface {
	CancelByEvent(ctx context.Context, eventID, actorID string, at time.Time) (orders int, tickets int, err error)
}

type AuditWriter interface {
	Create(ctx context.Context, e model.AuditEntry) error
}

// TxRunner menjalankan fn dalam satu transaksi (lihat repository.TxManager).
type TxRunner interface {
	WithTx(ctx context.Context, fn func(ctx context.Context) error) error
}

var (
	priceRe      = regexp.MustCompile(`^[0-9]{1,13}(\.[0-9]{1,2})?$`)
	validSorts   = map[string]bool{"start_at": true, "price": true, "created_at": true}
	validStatus  = map[string]bool{model.EventStatusDraft: true, model.EventStatusPublished: true, model.EventStatusCancelled: true}
	errEventGone = NewError(CodeNotFound, "Event tidak ditemukan")
)

type EventService struct {
	events EventRepository
	orders OrderCanceller
	audits AuditWriter
	tx     TxRunner
	clock  clock.Clock
}

func NewEventService(events EventRepository, orders OrderCanceller, audits AuditWriter, tx TxRunner, clk clock.Clock) *EventService {
	return &EventService{events: events, orders: orders, audits: audits, tx: tx, clock: clk}
}

// eventInput adalah hasil validasi request: semua field sudah bersih dan bertipe benar.
type eventInput struct {
	Name        string
	Description string
	Venue       string
	StartAt     time.Time
	EndAt       time.Time
	Price       string
	Quota       int
}

func (in eventInput) toEvent() *model.Event {
	return &model.Event{
		Name:        in.Name,
		Description: in.Description,
		Venue:       in.Venue,
		StartAt:     in.StartAt,
		EndAt:       in.EndAt,
		Price:       json.Number(in.Price),
		Quota:       in.Quota,
	}
}

// validateEventRequest memeriksa semua field sekaligus (tidak berhenti di error pertama).
func validateEventRequest(req model.EventRequest) (eventInput, []model.FieldError) {
	var in eventInput
	var details []model.FieldError
	add := func(field, msg string) {
		details = append(details, model.FieldError{Field: field, Message: msg})
	}

	in.Name = strings.TrimSpace(req.Name)
	if n := utf8.RuneCountInString(in.Name); n < 3 || n > 150 {
		add("name", "harus 3-150 karakter")
	}

	in.Description = strings.TrimSpace(req.Description)
	if utf8.RuneCountInString(in.Description) > 2000 {
		add("description", "maksimal 2000 karakter")
	}

	in.Venue = strings.TrimSpace(req.Venue)
	if n := utf8.RuneCountInString(in.Venue); n == 0 || n > 150 {
		add("venue", "wajib diisi, maksimal 150 karakter")
	}

	startAt, startErr := time.Parse(time.RFC3339, req.StartAt)
	if startErr != nil {
		add("start_at", "wajib diisi dengan format RFC 3339")
	} else {
		in.StartAt = startAt.UTC()
	}

	endAt, endErr := time.Parse(time.RFC3339, req.EndAt)
	if endErr != nil {
		add("end_at", "wajib diisi dengan format RFC 3339")
	} else {
		in.EndAt = endAt.UTC()
	}

	if startErr == nil && endErr == nil && !in.EndAt.After(in.StartAt) {
		add("end_at", "harus setelah start_at")
	}

	in.Price = string(req.Price)
	if !priceRe.MatchString(in.Price) {
		add("price", "wajib diisi, angka minimal 0 dengan maksimal 2 desimal")
	}

	in.Quota = req.Quota
	if in.Quota < 1 || in.Quota > 10000 {
		add("quota", "harus bilangan bulat 1-10000")
	}

	return in, details
}

func mapEventErr(err error) error {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return errEventGone
	case errors.Is(err, repository.ErrVersionConflict):
		return NewError(CodeVersionConflict, "Event sudah diubah oleh pengguna lain, muat ulang data terbaru")
	default:
		return err
	}
}

func (s *EventService) audit(ctx context.Context, actorID, entityID, action string, before, after any) error {
	return s.audits.Create(ctx, model.AuditEntry{
		ActorID:    actorID,
		ActorType:  model.ActorUser,
		EntityType: model.EntityEvent,
		EntityID:   entityID,
		Action:     action,
		Before:     before,
		After:      after,
	})
}

func newMeta(page, limit, total int) *model.Meta {
	pages := 0
	if total > 0 {
		pages = (total + limit - 1) / limit
	}
	return &model.Meta{Page: page, Limit: limit, TotalItems: total, TotalPages: pages}
}

// Create membuat event baru (selalu draft). Data dan audit log disimpan dalam satu transaksi.
func (s *EventService) Create(ctx context.Context, actorID string, req model.EventRequest) (*model.Event, error) {
	in, details := validateEventRequest(req)
	if len(details) == 0 && !in.StartAt.After(s.clock.Now()) {
		details = append(details, model.FieldError{Field: "start_at", Message: "harus di masa depan"})
	}
	if len(details) > 0 {
		return nil, NewValidationError("Validasi gagal", details...)
	}

	var created *model.Event
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		ev := in.toEvent()
		if err := s.events.Create(ctx, ev, actorID); err != nil {
			return err
		}
		if err := s.audit(ctx, actorID, ev.ID, "create", nil, ev); err != nil {
			return err
		}
		created = ev
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// List: admin boleh melihat semua status (dan memfilternya), selain admin hanya published.
func (s *EventService) List(ctx context.Context, role string, q model.EventQuery) ([]model.Event, *model.Meta, error) {
	var details []model.FieldError
	filter := model.EventFilter{
		Search: strings.TrimSpace(q.Search),
		Sort:   "start_at",
		Order:  "asc",
		Limit:  q.Limit,
		Offset: (q.Page - 1) * q.Limit,
	}

	if q.Sort != "" {
		if validSorts[q.Sort] {
			filter.Sort = q.Sort
		} else {
			details = append(details, model.FieldError{Field: "sort", Message: "harus start_at, price, atau created_at"})
		}
	}
	if q.Order != "" {
		if q.Order == "asc" || q.Order == "desc" {
			filter.Order = q.Order
		} else {
			details = append(details, model.FieldError{Field: "order", Message: "harus asc atau desc"})
		}
	}

	if role == model.RoleAdmin {
		if q.Status != "" {
			if validStatus[q.Status] {
				filter.Status = q.Status
			} else {
				details = append(details, model.FieldError{Field: "status", Message: "harus draft, published, atau cancelled"})
			}
		}
	} else {
		filter.Status = model.EventStatusPublished // parameter status diabaikan
	}

	if q.StartFrom != "" {
		t, err := time.Parse(time.RFC3339, q.StartFrom)
		if err != nil {
			details = append(details, model.FieldError{Field: "start_from", Message: "format harus RFC 3339"})
		} else {
			filter.StartFrom = &t
		}
	}
	if q.StartTo != "" {
		t, err := time.Parse(time.RFC3339, q.StartTo)
		if err != nil {
			details = append(details, model.FieldError{Field: "start_to", Message: "format harus RFC 3339"})
		} else {
			filter.StartTo = &t
		}
	}

	if len(details) > 0 {
		return nil, nil, NewValidationError("Parameter query tidak valid", details...)
	}

	events, total, err := s.events.List(ctx, filter)
	if err != nil {
		return nil, nil, err
	}
	return events, newMeta(q.Page, q.Limit, total), nil
}

// Get: event yang belum published dianggap TIDAK ADA bagi publik dan customer (404).
func (s *EventService) Get(ctx context.Context, role, id string) (*model.Event, error) {
	ev, err := s.events.GetByID(ctx, id)
	if err != nil {
		return nil, mapEventErr(err)
	}
	if role != model.RoleAdmin && ev.Status != model.EventStatusPublished {
		return nil, errEventGone
	}
	return ev, nil
}

// Update mengubah event dengan optimistic locking.
func (s *EventService) Update(ctx context.Context, actorID, id string, req model.EventRequest) (*model.Event, error) {
	in, details := validateEventRequest(req)
	if req.Version < 1 {
		details = append(details, model.FieldError{Field: "version", Message: "wajib diisi"})
	}
	if len(details) > 0 {
		return nil, NewValidationError("Validasi gagal", details...)
	}

	var updated *model.Event
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		// Kunci baris event: tidak ada transaksi lain yang bisa mengubahnya sampai kita selesai.
		current, err := s.events.GetByIDForUpdate(ctx, id)
		if err != nil {
			return mapEventErr(err)
		}
		if current.Status == model.EventStatusCancelled {
			return NewError(CodeInvalidState, "Event yang sudah dibatalkan tidak bisa diubah")
		}
		// Optimistic locking: version dari client harus sama dengan yang ada di database.
		if current.Version != req.Version {
			return mapEventErr(repository.ErrVersionConflict)
		}

		var problems []model.FieldError
		used := current.Quota - current.Available
		if in.Quota < used {
			problems = append(problems, model.FieldError{
				Field:   "quota",
				Message: fmt.Sprintf("tidak boleh lebih kecil dari tiket yang sudah terpakai (%d)", used),
			})
		}
		// start_at hanya wajib di masa depan kalau memang diubah.
		if !in.StartAt.Equal(current.StartAt) && !in.StartAt.After(s.clock.Now()) {
			problems = append(problems, model.FieldError{Field: "start_at", Message: "harus di masa depan"})
		}
		if len(problems) > 0 {
			return NewValidationError("Validasi gagal", problems...)
		}

		next, err := s.events.Update(ctx, id, in.toEvent(), req.Version)
		if err != nil {
			return mapEventErr(err)
		}
		if err := s.audit(ctx, actorID, id, "update", current, next); err != nil {
			return err
		}
		updated = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// Publish: hanya dari draft, dan hanya kalau start_at masih di masa depan.
func (s *EventService) Publish(ctx context.Context, actorID, id string) (*model.Event, error) {
	var published *model.Event
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		current, err := s.events.GetByIDForUpdate(ctx, id)
		if err != nil {
			return mapEventErr(err)
		}
		if current.Status != model.EventStatusDraft {
			return NewError(CodeInvalidState, "Hanya event berstatus draft yang bisa diterbitkan")
		}
		if !current.StartAt.After(s.clock.Now()) {
			return NewError(CodeInvalidState, "Event sudah dimulai, tidak bisa diterbitkan")
		}

		next, err := s.events.Publish(ctx, id)
		if err != nil {
			return mapEventErr(err)
		}
		if err := s.audit(ctx, actorID, id, "publish", current, next); err != nil {
			return err
		}
		published = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	return published, nil
}

// cancelAudit adalah isi "after" pada audit log cancel: snapshot event + alasannya.
type cancelAudit struct {
	model.Event
	Reason string `json:"reason"`
}

// Cancel membatalkan event DAN semua order pending/paid-nya dalam satu transaksi.
func (s *EventService) Cancel(ctx context.Context, actorID, id string, req model.CancelEventRequest) (*model.CancelEventResult, error) {
	reason := strings.TrimSpace(req.Reason)
	if n := utf8.RuneCountInString(reason); n < 5 || n > 255 {
		return nil, NewValidationError("Validasi gagal",
			model.FieldError{Field: "reason", Message: "wajib diisi, 5-255 karakter"})
	}

	var result *model.CancelEventResult
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		current, err := s.events.GetByIDForUpdate(ctx, id)
		if err != nil {
			return mapEventErr(err)
		}
		if current.Status == model.EventStatusCancelled {
			return NewError(CodeInvalidState, "Event sudah dibatalkan")
		}

		orders, tickets, err := s.orders.CancelByEvent(ctx, id, actorID, s.clock.Now())
		if err != nil {
			return err
		}

		next, err := s.events.Cancel(ctx, id, tickets)
		if err != nil {
			return mapEventErr(err)
		}
		if err := s.audit(ctx, actorID, id, "cancel", current, cancelAudit{Event: *next, Reason: reason}); err != nil {
			return err
		}

		result = &model.CancelEventResult{Event: *next, CancelledOrders: orders}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
