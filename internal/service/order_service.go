package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/bellala2/TiketEvent/internal/clock"
	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/repository"
)

const (
	maxTicketsPerCustomer = 5
	orderPaymentWindow    = 15 * time.Minute //buat bayar
)

var errOrderGone = NewError(CodeNotFound, "Order tidak ditemukan")

type OrderRepository interface {
	LockCustomer(ctx context.Context, userID string) error
	ActiveTickets(ctx context.Context, userID, eventID string) (int, error)
	Create(ctx context.Context, o *model.Order) error
	GetByID(ctx context.Context, id string) (*model.Order, error)
	GetByIDForUpdate(ctx context.Context, id string) (*model.Order, error)
	List(ctx context.Context, f model.OrderFilter) ([]model.Order, int, error)
	MarkPaid(ctx context.Context, id string, at time.Time) (*model.Order, error)
	MarkCancelled(ctx context.Context, id string, at time.Time) (*model.Order, error)
}

type StockRepository interface {
	ReserveTickets(ctx context.Context, eventID string, qty int, now time.Time) (*repository.Reservation, error)
	ReleaseTickets(ctx context.Context, eventID string, qty int) error
	GetByIDForUpdate(ctx context.Context, id string) (*model.Event, error)
}

type IdempotencyStore interface {
	Claim(ctx context.Context, userID, key, requestHash string) (bool, error)
	Get(ctx context.Context, userID, key string) (*model.IdempotencyRecord, error)
	Complete(ctx context.Context, userID, key string, status int, body any) error
	Release(ctx context.Context, userID, key string) error
}

type OrderService struct {
	orders OrderRepository
	stock  StockRepository
	audits AuditWriter
	keys   IdempotencyStore
	tx     TxRunner
	clock  clock.Clock
}

func NewOrderService(orders OrderRepository, stock StockRepository, audits AuditWriter,
	keys IdempotencyStore, tx TxRunner, clk clock.Clock) *OrderService {
	return &OrderService{orders: orders, stock: stock, audits: audits, keys: keys, tx: tx, clock: clk}
}

func (s *OrderService) audit(ctx context.Context, actorID, orderID, action string, before, after any) error {
	return s.audits.Create(ctx, model.AuditEntry{
		ActorID:    actorID,
		ActorType:  model.ActorUser,
		EntityType: model.EntityOrder,
		EntityID:   orderID,
		Action:     action,
		Before:     before,
		After:      after,
	})
}

func mapOrderErr(err error) error {
	if errors.Is(err, repository.ErrNotFound) {
		return errOrderGone
	}
	return err
}

func mapReserveErr(err error) error {
	var short *repository.InsufficientQuotaError
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return NewError(CodeNotFound, "Event tidak ditemukan")
	case errors.Is(err, repository.ErrEventStarted):
		return NewError(CodeInvalidState, "Event sudah dimulai")
	case errors.As(err, &short):
		return NewError(CodeInsufficientQuota, fmt.Sprintf("Sisa tiket tidak mencukupi, tersedia %d tiket", short.Available))
	default:
		return err
	}
}

func validateCreateOrder(req model.CreateOrderRequest) (string, int, error) {
	var details []model.FieldError
	id, err := uuid.Parse(req.EventID)
	if err != nil {
		details = append(details, model.FieldError{Field: "event_id", Message: "wajib diisi, harus berupa UUID"})
	}
	if req.Quantity < 1 || req.Quantity > maxTicketsPerCustomer {
		details = append(details, model.FieldError{Field: "quantity", Message: "maximal pembelian tiket nya adalah 5"})
	}
	if len(details) > 0 {
		return "", 0, NewValidationError("Validasi gagal", details...)
	}
	return id.String(), req.Quantity, nil
}

func requestHash(eventID string, qty int) (string, error) {
	b, err := json.Marshal(model.CreateOrderRequest{EventID: eventID, Quantity: qty})
	if err != nil {
		return "", fmt.Errorf("encode request: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func (s *OrderService) Create(ctx context.Context, userID, key string, req model.CreateOrderRequest) (*model.Order, bool, error) {
	eventID, qty, err := validateCreateOrder(req)
	if err != nil {
		return nil, false, err
	}
	hash, err := requestHash(eventID, qty)
	if err != nil {
		return nil, false, err
	}

	claimed, err := s.keys.Claim(ctx, userID, key, hash)
	if err != nil {
		return nil, false, err
	}
	if !claimed {
		return s.replay(ctx, userID, key, hash)
	}

	order, err := s.createOrder(ctx, userID, key, eventID, qty)
	if err != nil {
		_ = s.keys.Release(context.WithoutCancel(ctx), userID, key)
		return nil, false, err
	}
	return order, false, nil
}

func (s *OrderService) replay(ctx context.Context, userID, key, hash string) (*model.Order, bool, error) {
	rec, err := s.keys.Get(ctx, userID, key)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, false, NewError(CodeRequestInProgress, "Request dengan Idempotency-Key yang sama baru saja diproses, silakan coba lagi")
		}
		return nil, false, err
	}
	if rec.RequestHash != hash {
		return nil, false, NewError(CodeIdempotencyReused, "Idempotency-Key sudah dipakai untuk request yang berbeda")
	}
	if rec.ResponseStatus == nil {
		return nil, false, NewError(CodeRequestInProgress, "Request dengan Idempotency-Key yang sama sedang diproses")
	}
	var order model.Order
	if err := json.Unmarshal(rec.ResponseBody, &order); err != nil {
		return nil, false, fmt.Errorf("decode stored response: %w", err)
	}
	return &order, true, nil
}

func (s *OrderService) createOrder(ctx context.Context, userID, key, eventID string, qty int) (*model.Order, error) {
	var created *model.Order
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.orders.LockCustomer(ctx, userID); err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return NewError(CodeUnauthorized, "Token tidak valid atau sudah kedaluwarsa")
			}
			return err
		}

		now := s.clock.Now()
		res, err := s.stock.ReserveTickets(ctx, eventID, qty, now)
		if err != nil {
			return mapReserveErr(err)
		}

		active, err := s.orders.ActiveTickets(ctx, userID, eventID)
		if err != nil {
			return err
		}
		if active+qty > maxTicketsPerCustomer {
			return NewError(CodeTicketLimit, fmt.Sprintf(
				"Total tiket Anda untuk event ini akan melebihi %d (saat ini %d tiket)", maxTicketsPerCustomer, active))
		}

		order := &model.Order{
			UserID:    userID,
			Event:     model.OrderEvent{ID: eventID},
			Quantity:  qty,
			UnitPrice: json.Number(res.UnitPrice),
			ExpiresAt: now.Add(orderPaymentWindow),
		}
		if err := s.orders.Create(ctx, order); err != nil {
			return err
		}
		if err := s.audit(ctx, userID, order.ID, "create", nil, order); err != nil {
			return err
		}
		if err := s.keys.Complete(ctx, userID, key, 201, order); err != nil {
			return err
		}
		created = order
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

func (s *OrderService) Pay(ctx context.Context, userID, id string) (*model.Order, error) {
	var paid *model.Order
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		current, err := s.orders.GetByIDForUpdate(ctx, id)
		if err != nil {
			return mapOrderErr(err)
		}
		if current.UserID != userID {
			return errOrderGone
		}
		if current.Status != model.OrderStatusPending {
			return NewError(CodeInvalidState, fmt.Sprintf("Order tidak dapat dibayar karena berstatus %s", current.Status))
		}
		now := s.clock.Now()
		if !current.ExpiresAt.After(now) {
			return NewError(CodeInvalidState, "Order sudah melewati batas waktu pembayaran")
		}

		next, err := s.orders.MarkPaid(ctx, id, now)
		if err != nil {
			return mapOrderErr(err)
		}
		if err := s.audit(ctx, userID, id, "pay", current, next); err != nil {
			return err
		}
		paid = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	return paid, nil
}

func (s *OrderService) Cancel(ctx context.Context, userID, id string) (*model.Order, error) {
	var cancelled *model.Order
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		peek, err := s.orders.GetByID(ctx, id)
		if err != nil {
			return mapOrderErr(err)
		}
		if peek.UserID != userID {
			return errOrderGone
		}

		event, err := s.stock.GetByIDForUpdate(ctx, peek.Event.ID)
		if err != nil {
			return mapOrderErr(err)
		}
		current, err := s.orders.GetByIDForUpdate(ctx, id)
		if err != nil {
			return mapOrderErr(err)
		}

		if current.Status != model.OrderStatusPending && current.Status != model.OrderStatusPaid {
			return NewError(CodeInvalidState, fmt.Sprintf("Order tidak dapat dibatalkan karena berstatus %s", current.Status))
		}
		now := s.clock.Now()
		if !event.StartAt.After(now) {
			return NewError(CodeInvalidState, "Event sudah dimulai, order tidak bisa dibatalkan")
		}

		next, err := s.orders.MarkCancelled(ctx, id, now)
		if err != nil {
			return mapOrderErr(err)
		}
		if err := s.stock.ReleaseTickets(ctx, event.ID, current.Quantity); err != nil {
			return mapOrderErr(err)
		}
		if err := s.audit(ctx, userID, id, "cancel", current, next); err != nil {
			return err
		}
		cancelled = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	return cancelled, nil
}

var validOrderStatus = map[string]bool{
	model.OrderStatusPending: true, model.OrderStatusPaid: true,
	model.OrderStatusCancelled: true, model.OrderStatusExpired: true,
}

// get all
func (s *OrderService) List(ctx context.Context, userID, role string, q model.OrderQuery) ([]model.Order, *model.Meta, error) {
	var details []model.FieldError
	f := model.OrderFilter{Limit: q.Limit, Offset: (q.Page - 1) * q.Limit}

	if q.Status != "" {
		if validOrderStatus[q.Status] {
			f.Status = q.Status
		} else {
			details = append(details, model.FieldError{Field: "status", Message: "harus pending, paid, cancelled, atau expired"})
		}
	}
	if q.EventID != "" {
		if id, err := uuid.Parse(q.EventID); err != nil {
			details = append(details, model.FieldError{Field: "event_id", Message: "harus berupa UUID"})
		} else {
			f.EventID = id.String()
		}
	}
	if role == model.RoleAdmin {
		if q.UserID != "" {
			if id, err := uuid.Parse(q.UserID); err != nil {
				details = append(details, model.FieldError{Field: "user_id", Message: "harus berupa UUID"})
			} else {
				f.UserID = id.String()
			}
		}
	} else {
		f.UserID = userID
	}
	if len(details) > 0 {
		return nil, nil, NewValidationError("Parameter query tidak valid", details...)
	}

	orders, total, err := s.orders.List(ctx, f)
	if err != nil {
		return nil, nil, err
	}
	return orders, newMeta(q.Page, q.Limit, total), nil
}

// get by id
func (s *OrderService) Get(ctx context.Context, userID, role, id string) (*model.Order, error) {
	o, err := s.orders.GetByID(ctx, id)
	if err != nil {
		return nil, mapOrderErr(err)
	}
	if role != model.RoleAdmin && o.UserID != userID {
		return nil, errOrderGone
	}
	return o, nil
}
